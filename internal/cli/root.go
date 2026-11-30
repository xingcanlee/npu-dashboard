// Package cli implements the npudash command-line interface over the background
// daemon API (with automatic startup and --direct fallback).
package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/updater"
)

// App holds global CLI runtime flags and IO streams.
type App struct {
	JSON        bool
	ConfigPath  string
	NoAutoStart bool
	Direct      bool
	Stdout      io.Writer
	Stderr      io.Writer
	Stdin       io.Reader
}

// NewRootCommand builds the complete `npudash` command tree.
func NewRootCommand(app *App) *cobra.Command {
	if app == nil {
		app = &App{}
	}
	if app.Stdout == nil {
		app.Stdout = os.Stdout
	}
	if app.Stderr == nil {
		app.Stderr = os.Stderr
	}
	if app.Stdin == nil {
		app.Stdin = os.Stdin
	}

	root := &cobra.Command{
		Use:           "npudash",
		Short:         "昇腾 NPU 集群巡检、空闲调度与 SSH 免密管理 CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       model.AppVersion,
	}
	root.SetOut(app.Stdout)
	root.SetErr(app.Stderr)
	root.SetIn(app.Stdin)

	pf := root.PersistentFlags()
	pf.BoolVar(&app.JSON, "json", false, "以结构化 JSON 信封输出结果（供 Agent / 脚本解析）")
	pf.StringVar(&app.ConfigPath, "config", "", "指定配置文件路径（默认读取 NPUDASH_CONFIG 或用户配置目录）")
	pf.BoolVar(&app.NoAutoStart, "no-auto-start", false, "若后台服务未运行则直接报错，不自动拉起")
	pf.BoolVar(&app.Direct, "direct", false, "跳过后台服务，直接在当前进程内读写配置并执行")

	root.AddCommand(
		app.cmdInstall(),
		app.cmdUninstall(),
		app.cmdUpdate(),
		app.cmdStart(),
		app.cmdStop(),
		app.cmdStatus(),
		app.cmdDaemon(),
		app.cmdOpen(),
		app.cmdList(),
		app.cmdShow(),
		app.cmdFree(),
		app.cmdIdle(),
		app.cmdRefresh(),
		app.cmdDevice(),
		app.cmdDraft(),
		app.cmdKey(),
		app.cmdAuth(),
		app.cmdSettings(),
		app.cmdActivity(),
		app.cmdSkill(),
	)
	return root
}

// Execute runs the CLI with os.Args and returns an exit code.
func Execute(args []string) int {
	app := &App{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Stdin:  os.Stdin,
	}
	root := NewRootCommand(app)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		app.emitError(err)
		return 1
	}
	return 0
}

func (a *App) resolveConfigPaths() (cfgPath, cfgDir string, err error) {
	if a.ConfigPath != "" {
		_ = os.Setenv("NPUDASH_CONFIG", a.ConfigPath)
		_ = os.Setenv("NPU_CONSOLE_CONFIG", a.ConfigPath)
	}
	cfgPath, err = config.ResolveConfigPath()
	if err != nil {
		return "", "", err
	}
	return cfgPath, filepath.Dir(cfgPath), nil
}

func (a *App) resolveDaemonPort(explicit int, changed bool) int {
	if changed && explicit >= 1024 && explicit <= 65535 {
		return explicit
	}
	if raw := strings.TrimSpace(os.Getenv("NPUDASH_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 1024 && p <= 65535 {
			return p
		}
	}
	if cfgPath, _, err := a.resolveConfigPaths(); err == nil {
		if store, sErr := config.NewStore(cfgPath); sErr == nil {
			if p := store.Settings().Port; p >= 1024 && p <= 65535 {
				return p
			}
		}
	}
	return daemon.DefaultPort
}

func (a *App) resolveUpdateProxy(explicit string, changed bool) string {
	if changed {
		return updater.NormalizeProxyMode(explicit)
	}
	if cfgPath, _, err := a.resolveConfigPaths(); err == nil {
		if _, statErr := os.Stat(cfgPath); statErr == nil {
			if store, sErr := config.NewStore(cfgPath); sErr == nil {
				return updater.NormalizeProxyMode(store.Settings().UpdateProxy)
			}
		}
	}
	return model.UpdateProxyAuto
}

func (a *App) openDirect() (*console.Console, *draft.Store, string, error) {
	cfgPath, cfgDir, err := a.resolveConfigPaths()
	if err != nil {
		return nil, nil, "", err
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		return nil, nil, "", err
	}
	ds, err := draft.NewStore(cfgDir)
	if err != nil {
		return nil, nil, "", err
	}
	return console.New(store), ds, cfgPath, nil
}

func (a *App) daemonClient() (*daemon.Client, daemon.State, error) {
	return a.daemonClientWithPort(0, false)
}

func (a *App) daemonClientWithPort(explicitPort int, changed bool) (*daemon.Client, daemon.State, error) {
	cfgPath, cfgDir, err := a.resolveConfigPaths()
	if err != nil {
		return nil, daemon.State{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, daemon.State{}, fmt.Errorf("无法定位 npudash 可执行文件: %w", err)
	}
	port := a.resolveDaemonPort(explicitPort, changed)
	return daemon.EnsureRunning(exe, cfgPath, cfgDir, port, !a.NoAutoStart)
}
