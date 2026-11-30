package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
)

func (a *App) cmdStart() *cobra.Command {
	var port int
	cmd := &cobra.Command{
		Use:   "start",
		Short: "启动后台守护服务（幂等）",
		RunE: func(c *cobra.Command, _ []string) error {
			cfgPath, cfgDir, err := a.resolveConfigPaths()
			if err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			effectivePort := a.resolveDaemonPort(port, c.Flags().Changed("port"))
			st, err := daemon.StartBackground(exe, cfgPath, cfgDir, effectivePort)
			if err != nil {
				return newCLIError("daemon", err.Error(), "检查 daemon.log 获取详细原因", err)
			}
			return a.emitSuccess(map[string]any{
				"running":    true,
				"pid":        st.PID,
				"addr":       st.Addr,
				"url":        "http://" + st.Addr,
				"version":    st.Version,
				"startedAt":  st.StartedAt,
				"configPath": cfgPath,
			}, func(w io.Writer) {
				fmt.Fprintf(w, "后台服务已运行: http://%s (PID %d)\n", st.Addr, st.PID)
			})
		},
	}
	cmd.Flags().IntVar(&port, "port", daemon.DefaultPort, "监听端口（仅绑定 127.0.0.1）")
	return cmd
}

func (a *App) cmdStop() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "停止后台守护服务",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfgPath, cfgDir, err := a.resolveConfigPaths()
			if err != nil {
				return err
			}
			if err := daemon.Stop(cfgDir, cfgPath); err != nil {
				return err
			}
			return a.emitSuccess(map[string]any{"stopped": true}, func(w io.Writer) {
				fmt.Fprintln(w, "后台服务已停止")
			})
		},
	}
}

func (a *App) cmdStatus() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "查看后台守护服务状态",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfgPath, cfgDir, err := a.resolveConfigPaths()
			if err != nil {
				return err
			}
			c, st, err := daemon.Connect(cfgDir, cfgPath)
			if err != nil {
				res := daemon.HealthStatus{OK: true, Running: false, ConfigPath: cfgPath}
				return a.emitSuccess(res, func(w io.Writer) {
					fmt.Fprintf(w, "后台服务未运行（配置: %s）\n", cfgPath)
				})
			}
			hs, err := c.Health()
			if err != nil {
				hs = daemon.HealthStatus{OK: true, Running: true, PID: st.PID, Addr: st.Addr, Version: st.Version, ConfigPath: cfgPath}
			}
			return a.emitSuccess(hs, func(w io.Writer) {
				fmt.Fprintf(w, "运行中 | PID=%d | 地址=http://%s | 版本=%s | 巡检=%s | 正在巡检=%v\n",
					hs.PID, hs.Addr, hs.Version, formatPollingStatus(hs.PollingMode, hs.EffectiveRefreshSeconds), hs.Refreshing)
			})
		},
	}
}

func formatPollingStatus(mode string, sec int) string {
	switch mode {
	case "paused":
		return "空闲暂停"
	case "idle":
		return fmt.Sprintf("空闲降频 (%s)", formatIntervalShort(sec))
	default:
		return fmt.Sprintf("活跃 (%s)", formatIntervalShort(sec))
	}
}

func formatIntervalShort(sec int) string {
	if sec <= 0 {
		return "-"
	}
	if sec%3600 == 0 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	if sec%60 == 0 {
		return fmt.Sprintf("%dm", sec/60)
	}
	return fmt.Sprintf("%ds", sec)
}

func (a *App) cmdDaemon() *cobra.Command {
	var port int
	var strictPort bool
	daemonCmd := &cobra.Command{
		Use:    "daemon",
		Short:  "内部守护进程管理命令",
		Hidden: true,
	}
	runCmd := &cobra.Command{
		Use:   "run",
		Short: "在前台运行守护服务",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, ds, cfgPath, err := a.openDirect()
			if err != nil {
				return err
			}
			token, err := daemon.RandomToken()
			if err != nil {
				return err
			}
			srv := daemon.NewServer(c, ds, cfgPath, token)
			if err := srv.AcquireLock(); err != nil {
				return err
			}
			defer srv.ReleaseLock()
			effectivePort := a.resolveDaemonPort(port, cmd.Flags().Changed("port"))
			if _, err := srv.Listen(effectivePort, strictPort); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return srv.Serve(ctx)
		},
	}
	runCmd.Flags().IntVar(&port, "port", daemon.DefaultPort, "监听端口")
	runCmd.Flags().BoolVar(&strictPort, "strict-port", false, "端口被占用时直接失败而不回退")
	daemonCmd.AddCommand(runCmd)
	return daemonCmd
}

func (a *App) cmdOpen() *cobra.Command {
	var page string
	var port int
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "open",
		Short: "确保后台服务运行并在浏览器打开 Web 控制台",
		RunE: func(c *cobra.Command, _ []string) error {
			_, st, err := a.daemonClientWithPort(port, c.Flags().Changed("port"))
			if err != nil {
				return err
			}
			targetURL := fmt.Sprintf("http://%s/", st.Addr)
			if page != "" && page != "overview" {
				targetURL += "#/" + page
			}
			opened := false
			if !noBrowser {
				if err := openBrowser(targetURL); err != nil {
					fmt.Fprintf(a.Stderr, "未能自动打开浏览器，请手动访问: %s\n", targetURL)
				} else {
					opened = true
				}
			}
			return a.emitSuccess(map[string]any{
				"url":    targetURL,
				"addr":   st.Addr,
				"page":   page,
				"opened": opened,
				"pid":    st.PID,
			}, func(w io.Writer) {
				fmt.Fprintf(w, "Web 控制台地址: %s\n", targetURL)
			})
		},
	}
	cmd.Flags().StringVar(&page, "page", "overview", "初始页面 (overview|idle|batch|settings)")
	cmd.Flags().IntVar(&port, "port", daemon.DefaultPort, "若后台尚未启动，指定其监听端口")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "只输出网址，不自动拉起浏览器")
	return cmd
}

func openBrowser(rawURL string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL).Start()
	case "darwin":
		return exec.Command("open", rawURL).Start()
	default:
		return exec.Command("xdg-open", rawURL).Start()
	}
}
