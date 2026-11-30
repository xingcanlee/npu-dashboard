package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/model"
)

func (a *App) cmdDevice() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "device",
		Short: "管理 NPU 服务器与导入 OpenSSH 配置",
	}
	cmd.AddCommand(
		a.cmdDeviceAdd(),
		a.cmdDeviceRm(),
		a.cmdDeviceEnable(true),
		a.cmdDeviceEnable(false),
		a.cmdDeviceImportSSH(),
	)
	return cmd
}

func (a *App) cmdDeviceAdd() *cobra.Command {
	var in model.DeviceInput
	var disabled, verify bool
	cmd := &cobra.Command{
		Use:   "add",
		Short: "添加或更新一台 NPU 设备",
		RunE: func(_ *cobra.Command, _ []string) error {
			in.Enabled = !disabled
			var view model.DeviceView
			var verifyRes *model.ConnectionResult
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				v, _, err := c.UpsertDeviceByHostPort(in)
				if err != nil {
					return newCLIError("validation", err.Error(), "", err)
				}
				view = v
				if verify {
					res, vErr := c.VerifyDevice(v.Device.ID)
					if vErr != nil {
						return vErr
					}
					verifyRes = &res
					view = res.Device
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodPost, "/api/devices", in, &view); err != nil {
					return err
				}
				if verify {
					var res model.ConnectionResult
					if err := client.Do(http.MethodPost, "/api/devices/"+url.PathEscape(view.Device.ID)+"/verify", nil, &res); err != nil {
						return err
					}
					verifyRes = &res
					view = res.Device
				}
			}
			return a.emitSuccess(map[string]any{
				"device": view,
				"verify": verifyRes,
			}, func(w io.Writer) {
				fmt.Fprintf(w, "已保存设备 %s (%s@%s:%d, ID=%s)\n",
					view.Device.Name, view.Device.Username, view.Device.Host, view.Device.Port, view.Device.ID)
			})
		},
	}
	cmd.Flags().StringVar(&in.Host, "host", "", "设备 IP 或主机名（必填）")
	cmd.Flags().StringVar(&in.Name, "name", "", "设备显示名称")
	cmd.Flags().IntVar(&in.Port, "port", 22, "SSH 端口")
	cmd.Flags().StringVar(&in.Username, "user", "root", "SSH 用户名")
	cmd.Flags().StringVar(&in.Group, "group", "", "设备分组")
	cmd.Flags().StringVar(&in.KeyPath, "key", "", "本地 SSH 私钥路径")
	cmd.Flags().StringVar(&in.Notes, "notes", "", "备注")
	cmd.Flags().BoolVar(&disabled, "disabled", false, "添加后暂不启用定时巡检")
	cmd.Flags().BoolVar(&verify, "verify", false, "保存后立即验证免密登录")
	_ = cmd.MarkFlagRequired("host")
	return cmd
}

func (a *App) cmdDeviceRm() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <device>",
		Short: "从列表移除设备（不修改远端服务器）",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				dev, err := c.FindDevice(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
				if err := c.DeleteDevice(dev.ID); err != nil {
					return err
				}
				return a.emitSuccess(map[string]any{"deleted": dev.ID}, func(w io.Writer) {
					fmt.Fprintf(w, "已移除设备 %s (%s)\n", dev.Name, dev.ID)
				})
			}
			client, _, err := a.daemonClient()
			if err != nil {
				return err
			}
			var out map[string]any
			if err := client.Do(http.MethodDelete, "/api/devices/"+url.PathEscape(args[0]), nil, &out); err != nil {
				return err
			}
			return a.emitSuccess(out, func(w io.Writer) {
				fmt.Fprintf(w, "已移除设备 %s\n", args[0])
			})
		},
	}
}

func (a *App) cmdDeviceEnable(enable bool) *cobra.Command {
	use, short := "enable <device>", "启用设备定时巡检"
	if !enable {
		use, short = "disable <device>", "停用设备定时巡检"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var view model.DeviceView
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				dev, err := c.FindDevice(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
				view, err = c.SetDeviceEnabled(dev.ID, enable)
				if err != nil {
					return err
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodPost, "/api/devices/"+url.PathEscape(args[0])+"/enabled", map[string]bool{"enabled": enable}, &view); err != nil {
					return err
				}
			}
			return a.emitSuccess(view, func(w io.Writer) {
				fmt.Fprintf(w, "设备 %s enabled=%v\n", view.Device.Name, view.Device.Enabled)
			})
		},
	}
}

func (a *App) cmdDeviceImportSSH() *cobra.Command {
	var cfgPath string
	var aliases []string
	var verify, dryRun bool

	cmd := &cobra.Command{
		Use:   "import-ssh",
		Short: "从 ~/.ssh/config 发现并导入已有 OpenSSH 主机",
		RunE: func(_ *cobra.Command, _ []string) error {
			if dryRun || a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				hosts, err := c.DiscoverSSHHosts(cfgPath)
				if err != nil {
					return err
				}
				if dryRun {
					return a.emitSuccess(hosts, func(w io.Writer) {
						tw := newTable(w)
						fmt.Fprintln(tw, "ALIAS\tHOST\tPORT\tUSER\tEXISTING\tERROR")
						for _, h := range hosts {
							fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%v\t%s\n",
								h.Profile.Alias, h.Host, h.Port, h.Username, h.Existing, orDash(h.Error))
						}
						_ = tw.Flush()
					})
				}
				wanted := map[string]bool{}
				for _, al := range aliases {
					for _, part := range strings.Split(al, ",") {
						if t := strings.TrimSpace(part); t != "" {
							wanted[strings.ToLower(t)] = true
						}
					}
				}
				type resItem struct {
					Alias    string `json:"alias"`
					Host     string `json:"host"`
					Skipped  bool   `json:"skipped,omitempty"`
					OK       bool   `json:"ok"`
					Error    string `json:"error,omitempty"`
					DeviceID string `json:"deviceId,omitempty"`
				}
				var results []resItem
				for _, h := range hosts {
					if len(wanted) > 0 && !wanted[strings.ToLower(h.Profile.Alias)] {
						continue
					}
					if h.Existing {
						results = append(results, resItem{Alias: h.Profile.Alias, Host: h.Host, Skipped: true, OK: true})
						continue
					}
					if h.Error != "" {
						results = append(results, resItem{Alias: h.Profile.Alias, Host: h.Host, Error: h.Error})
						continue
					}
					v, err := c.SaveDevice(model.DeviceInput{Name: h.Profile.Alias, SSHProfile: h.Profile, Enabled: true})
					if err != nil {
						results = append(results, resItem{Alias: h.Profile.Alias, Host: h.Host, Error: err.Error()})
						continue
					}
					if verify {
						if _, vErr := c.VerifyDevice(v.Device.ID); vErr != nil {
							results = append(results, resItem{Alias: h.Profile.Alias, Host: h.Host, DeviceID: v.Device.ID, Error: vErr.Error()})
							continue
						}
					}
					results = append(results, resItem{Alias: h.Profile.Alias, Host: h.Host, DeviceID: v.Device.ID, OK: true})
				}
				return a.emitSuccess(results, func(w io.Writer) {
					fmt.Fprintf(w, "处理 %d 台 OpenSSH 主机\n", len(results))
				})
			}

			client, _, err := a.daemonClient()
			if err != nil {
				return err
			}
			var flatAliases []string
			for _, al := range aliases {
				for _, part := range strings.Split(al, ",") {
					if t := strings.TrimSpace(part); t != "" {
						flatAliases = append(flatAliases, t)
					}
				}
			}
			var results []map[string]any
			if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/ssh/import", map[string]any{
				"configPath": cfgPath,
				"aliases":    flatAliases,
				"verify":     verify,
			}, &results); err != nil {
				return err
			}
			return a.emitSuccess(results, func(w io.Writer) {
				fmt.Fprintf(w, "处理 %d 台 OpenSSH 主机\n", len(results))
			})
		},
	}
	cmd.Flags().StringVar(&cfgPath, "config", "", "OpenSSH 配置文件路径（默认 ~/.ssh/config）")
	cmd.Flags().StringSliceVar(&aliases, "alias", nil, "只导入指定主机别名（可多次传入或逗号分隔）")
	cmd.Flags().BoolVar(&verify, "verify", false, "导入后立即验证免密登录")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "仅列出可发现主机，不写入配置")
	return cmd
}
