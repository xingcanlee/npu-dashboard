package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/skillinstall"
	"npu-dashboard/internal/updater"
)

func (a *App) cmdInstall() *cobra.Command {
	var providers []string
	var project, skipBin, noPath, startDaemon, yes bool
	var port int

	cmd := &cobra.Command{
		Use:   "install",
		Short: "一站式安装 npudash 命令（自动加入 PATH）与 Agent Skill",
		RunE: func(c *cobra.Command, _ []string) error {
			var binPath string
			var inCurrentPath, userPathConfigured, pathUpdated bool
			if !skipBin {
				installedPath, okPath, err := ensureSelfInstalled()
				if err != nil {
					return newCLIError("install", err.Error(), "可尝试加 --skip-bin 仅安装 Skill", err)
				}
				binPath = installedPath
				inCurrentPath = okPath
				userPathConfigured = okPath
				if !noPath {
					if updated, pErr := ensureDirInUserPath(filepath.Dir(binPath)); pErr != nil {
						fmt.Fprintf(a.Stderr, "警告: 自动写入用户环境变量 PATH 失败: %v\n", pErr)
					} else {
						pathUpdated = updated
						userPathConfigured = true
					}
				}
			}

			selected := providers
			if len(selected) == 0 {
				detected := skillinstall.DetectAvailableProviders()
				if !yes && isInteractiveStdin() && !a.JSON {
					fmt.Fprintf(a.Stderr, "检测到可用 Agent Skill 目录: %s\n", strings.Join(detected, ", "))
					fmt.Fprintf(a.Stderr, "输入安装目标（逗号分隔，回车默认全部）[%s]: ", strings.Join(detected, ","))
					line, _ := bufio.NewReader(a.Stdin).ReadString('\n')
					line = strings.TrimSpace(line)
					if line != "" {
						selected = splitComma(line)
					} else {
						selected = detected
					}
				} else {
					selected = detected
				}
			}
			if project {
				selected = append(selected, "project")
			}

			var installedSkills []skillinstall.Status
			for _, target := range uniqueStrings(selected) {
				st, err := skillinstall.Install(skillinstall.Options{
					Target: target,
					Force:  true,
				})
				if err != nil {
					return newCLIError("skill", err.Error(), "", err)
				}
				installedSkills = append(installedSkills, st)
			}

			var daemonState *daemon.State
			if startDaemon {
				cfgPath, cfgDir, err := a.resolveConfigPaths()
				if err != nil {
					return err
				}
				exe := binPath
				if exe == "" {
					exe, err = os.Executable()
					if err != nil {
						return err
					}
				}
				effectivePort := a.resolveDaemonPort(port, c.Flags().Changed("port"))
				st, err := daemon.StartBackground(exe, cfgPath, cfgDir, effectivePort)
				if err != nil {
					return newCLIError("daemon", err.Error(), "", err)
				}
				daemonState = &st
			}

			return a.emitSuccess(map[string]any{
				"binPath":       binPath,
				"inPath":        userPathConfigured,
				"inCurrentPath": inCurrentPath,
				"pathUpdated":   pathUpdated,
				"skills":        installedSkills,
				"daemon":        daemonState,
			}, func(w io.Writer) {
				if binPath != "" {
					fmt.Fprintf(w, "已安装命令: %s\n", binPath)
					if pathUpdated {
						fmt.Fprintf(w, "已自动将 %s 添加到用户环境变量 PATH（新开终端即可直接运行 npudash）\n", filepath.Dir(binPath))
						if runtime.GOOS == "windows" && !inCurrentPath {
							fmt.Fprintln(w, `当前 PowerShell 如需立即生效，可执行: $env:Path = [Environment]::GetEnvironmentVariable("Path","Machine") + ";" + [Environment]::GetEnvironmentVariable("Path","User")`)
						}
					} else if !inCurrentPath && userPathConfigured {
						fmt.Fprintf(w, "用户环境变量 PATH 已包含 %s（当前终端如尚未生效，请新开终端或刷新 PATH）\n", filepath.Dir(binPath))
					} else if !userPathConfigured {
						fmt.Fprintf(w, "提示: 请将 %s 加入 PATH 环境变量，以便直接运行 npudash。\n", filepath.Dir(binPath))
					}
				}
				for _, sk := range installedSkills {
					fmt.Fprintf(w, "已安装 Skill [%s]: %s\n", sk.Target, sk.Path)
				}
				if daemonState != nil {
					fmt.Fprintf(w, "后台服务已启动: http://%s (PID %d)\n", daemonState.Addr, daemonState.PID)
				}
				fmt.Fprintln(w, "快速开始: npudash open  |  npudash ls")
			})
		},
	}

	cmd.Flags().StringSliceVar(&providers, "providers", nil, "指定安装 Skill 的目标（逗号分隔: agents,antigravity,claude,codex,cursor）")
	cmd.Flags().BoolVar(&project, "project", false, "同时安装到当前目录 ./.agents/skills/npudash")
	cmd.Flags().BoolVar(&skipBin, "skip-bin", false, "跳过复制可执行文件到用户 bin 目录")
	cmd.Flags().BoolVar(&noPath, "no-path", false, "不自动修改用户环境变量 PATH")
	cmd.Flags().BoolVar(&startDaemon, "start", false, "安装完成后立即启动后台服务")
	cmd.Flags().IntVar(&port, "port", daemon.DefaultPort, "配合 --start 指定后台监听端口")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "跳过交互确认，使用默认检测结果")
	return cmd
}

func defaultBinPath() (string, error) {
	if runtime.GOOS == "windows" {
		base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "npudash", "bin", "npudash.exe"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", "npudash"), nil
}

func ensureSelfInstalled() (string, bool, error) {
	src, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	if resolved, rErr := filepath.EvalSymlinks(src); rErr == nil {
		src = resolved
	}
	dest, err := defaultBinPath()
	if err != nil {
		return "", false, err
	}
	cleanupOldBinary(dest)

	if sameExecutablePath(src, dest) {
		return dest, dirInPath(filepath.Dir(dest)), nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", false, err
	}
	if err := copyBinaryReplace(src, dest); err != nil {
		return "", false, err
	}
	return dest, dirInPath(filepath.Dir(dest)), nil
}

func cleanupOldBinary(dest string) {
	_ = os.Remove(dest + ".old.exe")
	_ = os.Remove(dest + ".old")
}

func copyBinaryReplace(src, dest string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return updater.WriteBinaryAtomic(dest, data)
}

func sameExecutablePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func dirInPath(dir string) bool {
	cleanDir := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		e := filepath.Clean(strings.Trim(entry, `"`))
		if runtime.GOOS == "windows" {
			if strings.EqualFold(e, cleanDir) {
				return true
			}
		} else if e == cleanDir {
			return true
		}
	}
	return false
}

func isInteractiveStdin() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func splitComma(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		k := strings.ToLower(strings.TrimSpace(s))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}
