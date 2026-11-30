package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"npu-dashboard/internal/console"
	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/model"
)

func (a *App) cmdKey() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "key",
		Short: "查看或创建本地 SSH 密钥",
	}
	cmd.AddCommand(a.cmdKeyLs(), a.cmdKeyCreate())
	return cmd
}

func (a *App) cmdKeyLs() *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "列出本机发现的 SSH 私钥",
		RunE: func(_ *cobra.Command, _ []string) error {
			var keys []model.SSHKey
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				keys, err = c.ScanKeys()
				if err != nil {
					return err
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/keys", nil, &keys); err != nil {
					return err
				}
			}
			return a.emitSuccess(keys, func(w io.Writer) {
				if len(keys) == 0 {
					fmt.Fprintln(w, "未发现本地 SSH 密钥")
					return
				}
				tw := newTable(w)
				fmt.Fprintln(tw, "NAME\tTYPE\tENCRYPTED\tSOURCE\tPATH")
				for _, k := range keys {
					fmt.Fprintf(tw, "%s\t%s\t%v\t%s\t%s\n", k.Name, orDash(k.Type), k.Encrypted, k.Source, k.Path)
				}
				_ = tw.Flush()
			})
		},
	}
}

func (a *App) cmdKeyCreate() *cobra.Command {
	var name, comment string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "新建无密码短语 Ed25519 SSH 密钥对",
		RunE: func(_ *cobra.Command, _ []string) error {
			var key model.SSHKey
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				key, err = c.CreateKey(name, comment)
				if err != nil {
					return newCLIError("key", err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodPost, "/api/keys", map[string]string{
					"name":    name,
					"comment": comment,
				}, &key); err != nil {
					return err
				}
			}
			return a.emitSuccess(key, func(w io.Writer) {
				fmt.Fprintf(w, "已创建 SSH 密钥: %s (%s)\n", key.Path, key.Fingerprint)
			})
		},
	}
	cmd.Flags().StringVar(&name, "name", "id_ed25519_npudash", "密钥文件名")
	cmd.Flags().StringVar(&comment, "comment", "npudash", "公钥注释")
	return cmd
}

func (a *App) cmdAuth() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "验证或配置设备 SSH 免密登录",
	}
	cmd.AddCommand(a.cmdAuthVerify(), a.cmdAuthSetup(), a.cmdAuthResetHostKey())
	return cmd
}

func (a *App) cmdAuthVerify() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "verify [device]",
		Short: "验证免密登录是否可用",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if !all && len(args) == 0 {
				return newCLIError("validation", "请指定设备名/ID 或传 --all", "示例: npudash auth verify npu-01 --json", nil)
			}
			if all {
				views, err := a.fetchDevices(false)
				if err != nil {
					return err
				}
				type verifyItem struct {
					DeviceID  string `json:"deviceId"`
					Name      string `json:"name"`
					Host      string `json:"host"`
					OK        bool   `json:"ok"`
					Message   string `json:"message,omitempty"`
					ErrorKind string `json:"errorKind,omitempty"`
				}
				results := make([]verifyItem, len(views))
				if len(views) > 0 {
					if a.Direct {
						c, _, _, err := a.openDirect()
						if err != nil {
							return err
						}
						c.BeginBatch()
						defer func() { _ = c.EndBatch() }()
						workers := c.Settings().MaxConcurrency
						if workers <= 0 {
							workers = model.DefaultMaxConcurrency
						}
						if workers > model.MaxAllowedConcurrency {
							workers = model.MaxAllowedConcurrency
						}
						if workers > len(views) {
							workers = len(views)
						}
						sem := make(chan struct{}, workers)
						var wg sync.WaitGroup
						for i, dv := range views {
							wg.Add(1)
							go func(idx int, view model.DeviceView) {
								defer wg.Done()
								sem <- struct{}{}
								defer func() { <-sem }()
								res, vErr := c.VerifyDevice(view.Device.ID)
								item := verifyItem{DeviceID: view.Device.ID, Name: view.Device.Name, Host: view.Device.Host}
								if vErr != nil {
									item.Message = vErr.Error()
									item.ErrorKind = toCLIError(vErr).Code
								} else {
									item.OK = true
									item.Message = res.Message
								}
								results[idx] = item
							}(i, dv)
						}
						wg.Wait()
					} else {
						client, _, err := a.daemonClient()
						if err != nil {
							return err
						}
						ids := make([]string, len(views))
						hostByID := make(map[string]string, len(views))
						nameByID := make(map[string]string, len(views))
						for i, dv := range views {
							ids[i] = dv.Device.ID
							hostByID[dv.Device.ID] = dv.Device.Host
							nameByID[dv.Device.ID] = dv.Device.Name
						}
						var batchResp struct {
							Results []struct {
								ID        string `json:"id"`
								Name      string `json:"name"`
								OK        bool   `json:"ok"`
								Message   string `json:"message"`
								Error     string `json:"error"`
								ErrorKind string `json:"errorKind"`
							} `json:"results"`
						}
						if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/devices/batch", map[string]any{
							"action": "verify",
							"ids":    ids,
						}, &batchResp); err != nil {
							return err
						}
						results = make([]verifyItem, 0, len(batchResp.Results))
						for _, r := range batchResp.Results {
							name := r.Name
							if name == "" {
								name = nameByID[r.ID]
							}
							item := verifyItem{
								DeviceID: r.ID,
								Name:     name,
								Host:     hostByID[r.ID],
								OK:       r.OK,
							}
							if r.OK {
								item.Message = r.Message
							} else {
								item.Message = r.Error
								item.ErrorKind = r.ErrorKind
							}
							results = append(results, item)
						}
					}
				}
				return a.emitSuccess(results, func(w io.Writer) {
					tw := newTable(w)
					fmt.Fprintln(tw, "NAME\tHOST\tOK\tKIND\tMESSAGE")
					for _, r := range results {
						fmt.Fprintf(tw, "%s\t%s\t%v\t%s\t%s\n", r.Name, r.Host, r.OK, orDash(r.ErrorKind), r.Message)
					}
					_ = tw.Flush()
				})
			}

			var res model.ConnectionResult
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				dev, err := c.FindDevice(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
				res, err = c.VerifyDevice(dev.ID)
				if err != nil {
					return newCLIError(console.ErrorKind(err), err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/devices/"+url.PathEscape(args[0])+"/verify", nil, &res); err != nil {
					return err
				}
			}
			return a.emitSuccess(res, func(w io.Writer) {
				fmt.Fprintf(w, "%s: %s\n", res.Device.Device.Name, res.Message)
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "验证所有已配置设备")
	return cmd
}

func (a *App) cmdAuthSetup() *cobra.Command {
	var keyPath string
	var passwordStdin bool
	cmd := &cobra.Command{
		Use:   "setup <device>",
		Short: "通过终端无回显输入一次性密码为单台设备配置免密公钥",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var password string
			if passwordStdin {
				raw, err := io.ReadAll(a.Stdin)
				if err != nil {
					return err
				}
				password = strings.TrimRight(string(raw), "\r\n")
			} else {
				fd := int(os.Stdin.Fd())
				if !term.IsTerminal(fd) {
					return newCLIError("auth", "当前没有交互终端（TTY）来安全输入密码",
						"请让用户在终端运行 npudash auth setup，或通过 npudash open --page batch 网页批量配置免密登录", nil)
				}
				fmt.Fprintf(a.Stderr, "请输入 %s 的一次性 SSH 登录密码（输入不回显）: ", args[0])
				raw, err := term.ReadPassword(fd)
				fmt.Fprintln(a.Stderr)
				if err != nil {
					return err
				}
				password = string(raw)
			}
			if strings.TrimSpace(password) == "" {
				return newCLIError("auth", "密码不能为空", "", nil)
			}

			var res model.ConnectionResult
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				dev, err := c.FindDevice(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
				resolvedKey, err := c.EnsureUsableKey(keyPath)
				if err != nil {
					return newCLIError("key", err.Error(), "", err)
				}
				res, err = c.InstallKey(dev.ID, resolvedKey, password)
				if err != nil {
					return newCLIError(console.ErrorKind(err), err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/devices/"+url.PathEscape(args[0])+"/install-key", map[string]string{
					"keyPath":  keyPath,
					"password": password,
				}, &res); err != nil {
					return err
				}
			}
			return a.emitSuccess(res, func(w io.Writer) {
				fmt.Fprintf(w, "%s: %s\n", res.Device.Device.Name, res.Message)
			})
		},
	}
	cmd.Flags().StringVar(&keyPath, "key", "", "指定要安装的私钥路径")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "从标准输入读取一次性密码（用于管道脚本）")
	return cmd
}

func (a *App) cmdAuthResetHostKey() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "reset-hostkey <device>",
		Short: "清除已记录的主机公钥指纹（需先向用户确认无中间人风险）",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if !yes {
				return newCLIError("hostkey", "清除主机指纹属于敏感操作，必须显式传入 --yes",
					"请先向用户核实主机是否重装或更换 IP，再执行 reset-hostkey --yes", nil)
			}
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
				view, err = c.ResetHostFingerprint(dev.ID)
				if err != nil {
					return err
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodPost, "/api/devices/"+url.PathEscape(args[0])+"/reset-hostkey", nil, &view); err != nil {
					return err
				}
			}
			return a.emitSuccess(view, func(w io.Writer) {
				fmt.Fprintf(w, "已清除 %s 的主机指纹记录，请重新运行 npudash auth verify %s\n", view.Device.Name, view.Device.Name)
			})
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "确认清除旧主机指纹")
	return cmd
}
