package cli

import (
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/skillinstall"
	"npu-dashboard/internal/updater"
)

func (a *App) cmdSettings() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "查看或修改控制台设置",
	}
	getCmd := &cobra.Command{
		Use:   "get",
		Short: "读取当前设置",
		RunE: func(_ *cobra.Command, _ []string) error {
			var st model.Settings
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				boot, err := c.Bootstrap()
				if err != nil {
					return err
				}
				st = boot.Settings
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/settings", nil, &st); err != nil {
					return err
				}
			}
			return a.emitSuccess(st, func(w io.Writer) {
				fmt.Fprintf(w, "端口=%d | 刷新间隔=%ds | 并发数=%d | 主题=%s | 更新代理=%s | 我的关键词=%q | 默认密钥=%q\n",
					effectivePortDisplay(st.Port), st.RefreshSeconds, effectiveConcurrencyDisplay(st.MaxConcurrency), st.Theme, updater.NormalizeProxyMode(st.UpdateProxy), st.MyKeywords, st.DefaultKeyPath)
			})
		},
	}

	var refreshSec, port, maxConcurrency int
	var myKeywords, theme, defaultKey, updateProxy string
	setCmd := &cobra.Command{
		Use:   "set",
		Short: "更新设置",
		RunE: func(cCmd *cobra.Command, _ []string) error {
			var cur model.Settings
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				boot, err := c.Bootstrap()
				if err != nil {
					return err
				}
				cur = boot.Settings
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/settings", nil, &cur); err != nil {
					return err
				}
			}
			if cCmd.Flags().Changed("refresh-seconds") {
				cur.RefreshSeconds = refreshSec
			}
			if cCmd.Flags().Changed("concurrency") {
				cur.MaxConcurrency = maxConcurrency
			}
			if cCmd.Flags().Changed("port") {
				cur.Port = port
			}
			if cCmd.Flags().Changed("my-keywords") {
				cur.MyKeywords = myKeywords
			}
			if cCmd.Flags().Changed("theme") {
				cur.Theme = theme
			}
			if cCmd.Flags().Changed("default-key") {
				cur.DefaultKeyPath = defaultKey
			}
			if cCmd.Flags().Changed("update-proxy") {
				cur.UpdateProxy = updateProxy
			}

			var saved model.Settings
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				saved, err = c.SaveSettings(cur)
				if err != nil {
					return newCLIError("validation", err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodPut, "/api/settings", cur, &saved); err != nil {
					return err
				}
			}
			return a.emitSuccess(saved, func(w io.Writer) {
				fmt.Fprintf(w, "已保存设置: 端口=%d | 刷新间隔=%ds | 并发数=%d | 主题=%s | 更新代理=%s | 我的关键词=%q\n",
					effectivePortDisplay(saved.Port), saved.RefreshSeconds, effectiveConcurrencyDisplay(saved.MaxConcurrency), saved.Theme, updater.NormalizeProxyMode(saved.UpdateProxy), saved.MyKeywords)
			})
		},
	}
	setCmd.Flags().IntVar(&port, "port", 0, "后台默认监听端口 (1024-65535，设为 0 则使用 47821；修改后重启后台生效)")
	setCmd.Flags().IntVar(&refreshSec, "refresh-seconds", 30, "后台自动巡检间隔（10-3600 秒）")
	setCmd.Flags().IntVar(&maxConcurrency, "concurrency", model.DefaultMaxConcurrency, "最大并发巡检数 (1-64)")
	setCmd.Flags().StringVar(&myKeywords, "my-keywords", "", "识别“我的任务”关键词（逗号分隔）")
	setCmd.Flags().StringVar(&theme, "theme", "auto", "外观主题 (auto|light|dark)")
	setCmd.Flags().StringVar(&defaultKey, "default-key", "", "默认 SSH 私钥路径")
	setCmd.Flags().StringVar(&updateProxy, "update-proxy", model.UpdateProxyAuto, "更新代理模式 (auto|system|direct)")

	cmd.AddCommand(getCmd, setCmd)
	return cmd
}

func (a *App) cmdActivity() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "activity",
		Short: "查看设备上下线与认证审计记录",
		RunE: func(_ *cobra.Command, _ []string) error {
			var items []model.Activity
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				items = c.GetActivity()
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/activity", nil, &items); err != nil {
					return err
				}
			}
			if limit > 0 && len(items) > limit {
				items = items[:limit]
			}
			return a.emitSuccess(items, func(w io.Writer) {
				if len(items) == 0 {
					fmt.Fprintln(w, "暂无活动记录")
					return
				}
				tw := newTable(w)
				fmt.Fprintln(tw, "TIME\tKIND\tDEVICE\tMESSAGE")
				for _, it := range items {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Time, it.Kind, orDash(it.DeviceName), it.Message)
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "最多显示条数")
	return cmd
}

func (a *App) cmdSkill() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "安装或管理内嵌的 Agent Skill (SKILL.md)",
	}

	var target, dir string
	var force bool
	installCmd := &cobra.Command{
		Use:   "install",
		Short: "安装 npudash Agent Skill 到标准目录",
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := skillinstall.Install(skillinstall.Options{
				Target: target,
				Dir:    dir,
				Force:  force,
			})
			if err != nil {
				return newCLIError("skill", err.Error(), "如确认覆盖已有自定义改动，请追加 --force", err)
			}
			return a.emitSuccess(st, func(w io.Writer) {
				fmt.Fprintf(w, "Skill 已安装到 %s (v%s, %d 个文件)\n", st.Path, st.Version, len(st.Files))
			})
		},
	}
	installCmd.Flags().StringVar(&target, "target", "agents", "安装目标 (agents|claude|codex|cursor|antigravity|project)")
	installCmd.Flags().StringVar(&dir, "dir", "", "自定义安装目录")
	installCmd.Flags().BoolVar(&force, "force", false, "强制覆盖已存在或修改过的 skill 文件")

	var stTarget, stDir string
	var stAll bool
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "检查 Agent Skill 安装状态",
		RunE: func(_ *cobra.Command, _ []string) error {
			if stAll {
				statuses := make([]skillinstall.Status, 0, len(skillinstall.KnownProviders))
				for _, target := range skillinstall.KnownProviders {
					statuses = append(statuses, skillinstall.Inspect(skillinstall.Options{Target: target}))
				}
				return a.emitSuccess(map[string]any{
					"version": model.AppVersion,
					"targets": statuses,
				}, func(w io.Writer) {
					tw := newTable(w)
					fmt.Fprintln(tw, "TARGET\tINSTALLED\tUP_TO_DATE\tMODIFIED\tVERSION\tPATH")
					for _, st := range statuses {
						fmt.Fprintf(tw, "%s\t%v\t%v\t%v\t%s\t%s\n",
							st.Target, st.Installed, st.UpToDate, st.Modified, orDash(st.Version), st.Path)
					}
					_ = tw.Flush()
				})
			}
			st := skillinstall.Inspect(skillinstall.Options{Target: stTarget, Dir: stDir})
			return a.emitSuccess(st, func(w io.Writer) {
				fmt.Fprintf(w, "目标=%s | 路径=%s | 已安装=%v | 最新=%v | 本地修改=%v\n",
					st.Target, st.Path, st.Installed, st.UpToDate, st.Modified)
			})
		},
	}
	statusCmd.Flags().StringVar(&stTarget, "target", "agents", "检查目标 (agents|claude|codex|cursor|antigravity|project)")
	statusCmd.Flags().StringVar(&stDir, "dir", "", "自定义目录")
	statusCmd.Flags().BoolVar(&stAll, "all", false, "检查全部支持客户端的 Skill 安装状态")

	var unTarget, unDir string
	var unForce bool
	uninstallCmd := &cobra.Command{
		Use:   "uninstall",
		Short: "卸载已安装的 npudash Agent Skill",
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := skillinstall.Uninstall(skillinstall.Options{
				Target: unTarget,
				Dir:    unDir,
				Force:  unForce,
			})
			if err != nil {
				return newCLIError("skill", err.Error(), "", err)
			}
			return a.emitSuccess(st, func(w io.Writer) {
				fmt.Fprintf(w, "已卸载 Skill: %s\n", st.Path)
			})
		},
	}
	uninstallCmd.Flags().StringVar(&unTarget, "target", "agents", "卸载目标")
	uninstallCmd.Flags().StringVar(&unDir, "dir", "", "自定义目录")
	uninstallCmd.Flags().BoolVar(&unForce, "force", false, "强制删除非 npudash 托管的目录")

	showCmd := &cobra.Command{
		Use:   "show",
		Short: "输出内嵌的 SKILL.md 原文",
		RunE: func(_ *cobra.Command, _ []string) error {
			content, err := skillinstall.ReadMain()
			if err != nil {
				return err
			}
			if a.JSON {
				return a.emitSuccess(map[string]string{"skillMd": content}, nil)
			}
			fmt.Fprint(a.Stdout, content)
			return nil
		},
	}

	syncCmd := &cobra.Command{
		Use:   "sync",
		Short: "同步更新本机已安装的 npudash Agent Skill",
		RunE: func(_ *cobra.Command, _ []string) error {
			cwd, _ := os.Getwd()
			synced := skillinstall.SyncInstalledTargets(cwd)
			if synced == nil {
				synced = []skillinstall.Status{}
			}
			return a.emitSuccess(map[string]any{
				"version": model.AppVersion,
				"synced":  synced,
			}, func(w io.Writer) {
				if len(synced) == 0 {
					fmt.Fprintln(w, "所有已安装的 Skill 均为最新")
					return
				}
				for _, sk := range synced {
					fmt.Fprintf(w, "已同步 Skill [%s]: %s (v%s)\n", sk.Target, sk.Path, sk.Version)
				}
			})
		},
	}

	cmd.AddCommand(installCmd, statusCmd, uninstallCmd, showCmd, syncCmd)
	return cmd
}

func effectivePortDisplay(p int) int {
	if p >= 1024 && p <= 65535 {
		return p
	}
	return 47821
}

func effectiveConcurrencyDisplay(n int) int {
	if n <= 0 {
		return model.DefaultMaxConcurrency
	}
	return n
}
