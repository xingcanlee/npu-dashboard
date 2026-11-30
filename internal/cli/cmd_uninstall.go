package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/skillinstall"
)

func (a *App) cmdUninstall() *cobra.Command {
	var purgeConfig, project bool

	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "卸载 npudash（停止后台、移除环境变量 PATH、删除二进制与已安装 Skill）",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfgPath, cfgDir, err := a.resolveConfigPaths()
			if err != nil {
				return err
			}

			// 1. Stop running daemon.
			_ = daemon.Stop(cfgDir, cfgPath)

			// 2. Remove managed skills.
			targets := append([]string(nil), skillinstall.KnownProviders...)
			if project {
				targets = append(targets, "project")
			}
			var removedSkills []string
			for _, t := range targets {
				st := skillinstall.Inspect(skillinstall.Options{Target: t})
				if !st.Installed {
					continue
				}
				if _, uErr := skillinstall.Uninstall(skillinstall.Options{Target: t}); uErr == nil {
					removedSkills = append(removedSkills, st.Path)
				}
			}

			// 3. Remove user bin dir from PATH.
			binPath, err := defaultBinPath()
			if err != nil {
				return err
			}
			binDir := filepath.Dir(binPath)
			pathRemoved, pathErr := removeDirFromUserPath(binDir)
			if pathErr != nil {
				fmt.Fprintf(a.Stderr, "警告: 清理用户环境变量 PATH 失败: %v\n", pathErr)
			}

			// 4. Remove binary and empty install dir (handling Windows self-delete).
			cleanupOldBinary(binPath)
			binRemoved := false
			deferredDelete := false
			if _, statErr := os.Stat(binPath); statErr == nil {
				curExe, _ := os.Executable()
				if resolved, rErr := filepath.EvalSymlinks(curExe); rErr == nil {
					curExe = resolved
				}
				if runtime.GOOS == "windows" && sameExecutablePath(curExe, binPath) {
					scheduleWindowsSelfDelete(binPath, binDir, filepath.Dir(binDir))
					binRemoved = true
					deferredDelete = true
				} else if rmErr := os.Remove(binPath); rmErr == nil {
					binRemoved = true
					_ = os.Remove(binDir)
					_ = os.Remove(filepath.Dir(binDir))
				}
			}

			// 5. Optionally purge config/state dir.
			configPurged := false
			if purgeConfig {
				if rmErr := os.RemoveAll(cfgDir); rmErr == nil {
					configPurged = true
				}
			}

			return a.emitSuccess(map[string]any{
				"binPath":        binPath,
				"binRemoved":     binRemoved,
				"deferredDelete": deferredDelete,
				"pathRemoved":    pathRemoved,
				"removedSkills":  removedSkills,
				"configPurged":   configPurged,
			}, func(w io.Writer) {
				fmt.Fprintf(w, "卸载完成:\n")
				fmt.Fprintf(w, "- 后台服务已停止\n")
				fmt.Fprintf(w, "- 环境变量 PATH 已清理: %v\n", pathRemoved)
				fmt.Fprintf(w, "- 已移除 Skill: %d 个\n", len(removedSkills))
				if deferredDelete {
					fmt.Fprintf(w, "- 可执行文件将在进程退出后自动删除: %s\n", binPath)
				} else {
					fmt.Fprintf(w, "- 可执行文件已移除: %v (%s)\n", binRemoved, binPath)
				}
				if configPurged {
					fmt.Fprintf(w, "- 已清理配置目录: %s\n", cfgDir)
				} else {
					fmt.Fprintf(w, "- 配置目录已保留: %s（如需一并删除可加 --purge-config）\n", cfgDir)
				}
			})
		},
	}

	cmd.Flags().BoolVar(&purgeConfig, "purge-config", false, "同时删除配置、空闲历史和草稿目录")
	cmd.Flags().BoolVar(&project, "project", false, "同时卸载当前目录下的 ./.agents/skills/npudash")
	return cmd
}

func scheduleWindowsSelfDelete(binPath, binDir, rootDir string) {
	q := func(p string) string {
		return `"` + strings.ReplaceAll(p, `"`, "") + `"`
	}
	script := fmt.Sprintf("ping -n 2 127.0.0.1 >nul & del /f /q %s >nul 2>&1 & rmdir %s >nul 2>&1 & rmdir %s >nul 2>&1",
		q(binPath), q(binDir), q(rootDir))
	cmd := exec.Command("cmd.exe", "/c", script)
	_ = cmd.Start()
}
