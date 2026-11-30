package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/skillinstall"
	"npu-dashboard/internal/updater"
)

func (a *App) cmdUpdate() *cobra.Command {
	var repo, proxyFlag string
	var checkOnly bool
	var applyStaged, targetPath string
	var waitPID, restartPort int
	var restartDaemon bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "从 GitHub Releases 检查并自更新 npudash 与已安装的 Skill",
		RunE: func(cCmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(applyStaged) != "" {
				return a.runApplyStaged(applyStaged, targetPath, waitPID, restartDaemon, restartPort)
			}

			repo = updater.ResolveRepo(repo)
			proxyMode := a.resolveUpdateProxy(proxyFlag, cCmd.Flags().Changed("proxy"))
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			rel, trace, err := updater.FetchLatestWithProxy(ctx, repo, model.AppVersion, proxyMode)
			if err != nil {
				hint := "可确认 GitHub Release 已发布，或通过 NPUDASH_REPO / GITHUB_TOKEN / --proxy 配置仓库、凭据与代理"
				if routeText := updater.FormatProxyRoute(trace.Route, trace.ProxyURL); routeText != "" {
					hint = fmt.Sprintf("本次连接方式: %s；%s", routeText, hint)
				}
				return newCLIError("network", err.Error(), hint, err)
			}
			upToDate := !rel.UpdateAvailable

			if checkOnly || upToDate {
				routeText := updater.FormatProxyRoute(trace.Route, trace.ProxyURL)
				return a.emitSuccess(map[string]any{
					"repo":       rel.Repo,
					"current":    rel.CurrentVersion,
					"latest":     rel.LatestVersion,
					"upToDate":   upToDate,
					"assetName":  rel.AssetName,
					"assetFound": rel.AssetFound,
					"proxyMode":  proxyMode,
					"proxyRoute": trace.Route,
					"proxyUrl":   trace.ProxyURL,
					"release":    rel,
				}, func(w io.Writer) {
					if upToDate {
						fmt.Fprintf(w, "当前已是最新版本 v%s", rel.CurrentVersion)
					} else {
						fmt.Fprintf(w, "发现新版本 v%s（当前 v%s），运行 npudash update 即可升级", rel.LatestVersion, rel.CurrentVersion)
					}
					if routeText != "" {
						fmt.Fprintf(w, "（连接方式: %s）", routeText)
					}
					fmt.Fprintln(w)
					if !upToDate && rel.Body != "" {
						fmt.Fprintf(w, "\n更新内容:\n%s\n", rel.Body)
					}
				})
			}

			if !rel.AssetFound {
				return newCLIError("not_found", fmt.Sprintf("Release %s 中未找到当前平台产物 %s", rel.TagName, rel.AssetName), "", nil)
			}

			newBin, dlTrace, err := updater.DownloadAndExtractWithProxy(ctx, rel, runtime.GOOS, runtime.GOARCH, proxyMode)
			if dlTrace.Route != "" {
				trace = dlTrace
			}
			if err != nil {
				hint := ""
				if routeText := updater.FormatProxyRoute(trace.Route, trace.ProxyURL); routeText != "" {
					hint = "本次连接方式: " + routeText
				}
				return newCLIError("network", err.Error(), hint, err)
			}

			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
				exe = resolved
			}

			cfgPath, cfgDir, err := a.resolveConfigPaths()
			if err != nil {
				return err
			}
			wasRunning := false
			var prevPort int
			if _, _, cErr := daemon.Connect(cfgDir, cfgPath); cErr == nil {
				wasRunning = true
				prevPort = a.resolveDaemonPort(0, false)
				if stopErr := daemon.Stop(cfgDir, cfgPath); stopErr != nil {
					return newCLIError("daemon", stopErr.Error(), "请等待当前后台任务完成后重试 npudash update", stopErr)
				}
			}

			if err := updater.WriteBinaryAtomic(exe, newBin); err != nil {
				return newCLIError("internal", err.Error(), "", err)
			}

			cwd, _ := os.Getwd()
			syncedTargets := syncSkillsPreferringNewBinary(exe, cwd)

			if wasRunning {
				_, _ = daemon.StartBackground(exe, cfgPath, cfgDir, prevPort)
			}

			routeText := updater.FormatProxyRoute(trace.Route, trace.ProxyURL)
			return a.emitSuccess(map[string]any{
				"updated":      true,
				"from":         rel.CurrentVersion,
				"to":           rel.LatestVersion,
				"binPath":      exe,
				"syncedSkills": syncedTargets,
				"restarted":    wasRunning,
				"proxyMode":    proxyMode,
				"proxyRoute":   trace.Route,
				"proxyUrl":     trace.ProxyURL,
				"release":      rel,
			}, func(w io.Writer) {
				fmt.Fprintf(w, "已更新 npudash: v%s -> v%s (%s)\n", rel.CurrentVersion, rel.LatestVersion, exe)
				if routeText != "" {
					fmt.Fprintf(w, "本次连接方式: %s\n", routeText)
				}
				if len(syncedTargets) > 0 {
					fmt.Fprintf(w, "已同步更新 %d 个 Agent Skill 目录\n", len(syncedTargets))
				}
			})
		},
	}

	cmd.Flags().StringVar(&repo, "repo", "", "GitHub 仓库 (owner/repo)，默认 xingcanlee/npu-dashboard")
	cmd.Flags().StringVar(&proxyFlag, "proxy", "", "代理配置 (auto|system|direct)，默认读取设置或 auto")
	cmd.Flags().BoolVar(&checkOnly, "check", false, "仅检查是否有新版本，不下载或替换")
	cmd.Flags().StringVar(&applyStaged, "apply-staged", "", "内部参数：从暂存文件完成自更新")
	cmd.Flags().StringVar(&targetPath, "target", "", "内部参数：目标二进制路径")
	cmd.Flags().IntVar(&waitPID, "wait-pid", 0, "内部参数：等待退出的后台进程 PID")
	cmd.Flags().BoolVar(&restartDaemon, "restart-daemon", false, "内部参数：更新完成后重启后台服务")
	cmd.Flags().IntVar(&restartPort, "port", 0, "内部参数：重启后台服务的端口")
	_ = cmd.Flags().MarkHidden("apply-staged")
	_ = cmd.Flags().MarkHidden("target")
	_ = cmd.Flags().MarkHidden("wait-pid")
	_ = cmd.Flags().MarkHidden("restart-daemon")
	_ = cmd.Flags().MarkHidden("port")
	return cmd
}

func (a *App) runApplyStaged(stagedPath, targetPath string, waitPID int, restartDaemon bool, port int) error {
	cfgPath, cfgDir, err := a.resolveConfigPaths()
	if err != nil {
		return err
	}

	if waitPID > 0 {
		deadline := time.Now().Add(15 * time.Second)
		stopSent := false
		for daemon.ProcessAlive(waitPID) && time.Now().Before(deadline) {
			if !stopSent && time.Now().After(deadline.Add(-10*time.Second)) {
				_ = daemon.Stop(cfgDir, cfgPath)
				stopSent = true
			}
			time.Sleep(150 * time.Millisecond)
		}
	}

	if strings.TrimSpace(targetPath) == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		targetPath = exe
	}
	if resolved, rErr := filepath.EvalSymlinks(targetPath); rErr == nil {
		targetPath = resolved
	}

	data, err := os.ReadFile(stagedPath)
	if err != nil {
		return newCLIError("internal", fmt.Sprintf("读取暂存更新包失败: %v", err), "", err)
	}
	if err := updater.WriteBinaryAtomic(targetPath, data); err != nil {
		return newCLIError("internal", err.Error(), "", err)
	}
	_ = os.Remove(stagedPath)

	cwd, _ := os.Getwd()
	syncedTargets := syncSkillsPreferringNewBinary(targetPath, cwd)

	var restarted bool
	if restartDaemon {
		effectivePort := a.resolveDaemonPort(port, port > 0)
		if _, sErr := daemon.StartBackground(targetPath, cfgPath, cfgDir, effectivePort); sErr == nil {
			restarted = true
		}
	}

	return a.emitSuccess(map[string]any{
		"applied":      true,
		"binPath":      targetPath,
		"syncedSkills": syncedTargets,
		"restarted":    restarted,
	}, func(w io.Writer) {
		fmt.Fprintf(w, "已完成更新应用: %s\n", targetPath)
	})
}

func syncSkillsPreferringNewBinary(binPath, cwd string) []string {
	if targets, err := updater.SyncSkillsWithBinary(binPath, cwd); err == nil {
		return targets
	}
	synced := skillinstall.SyncInstalledTargets(cwd)
	out := make([]string, 0, len(synced))
	for _, st := range synced {
		if st.Target != "" {
			out = append(out, st.Target)
		}
	}
	return out
}
