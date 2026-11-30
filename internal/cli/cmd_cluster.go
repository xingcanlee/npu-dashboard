package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/model"
)

func (a *App) fetchDevices(refresh bool) ([]model.DeviceView, error) {
	if a.Direct {
		c, _, _, err := a.openDirect()
		if err != nil {
			return nil, err
		}
		if refresh {
			_, _ = c.RefreshAll()
		}
		boot, err := c.Bootstrap()
		if err != nil {
			return nil, err
		}
		return boot.Devices, nil
	}
	client, _, err := a.daemonClient()
	if err != nil {
		return nil, err
	}
	path := "/api/devices"
	var views []model.DeviceView
	if refresh {
		path += "?refresh=1"
		if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodGet, path, nil, &views); err != nil {
			return nil, err
		}
		return views, nil
	}
	if err := client.Do(http.MethodGet, path, nil, &views); err != nil {
		return nil, err
	}
	return views, nil
}

func (a *App) cmdList() *cobra.Command {
	var onlyIdle bool
	var group, series, state string
	var refresh bool

	cmd := &cobra.Command{
		Use:   "ls",
		Short: "查看设备与 NPU 卡使用情况",
		RunE: func(_ *cobra.Command, _ []string) error {
			views, err := a.fetchDevices(refresh)
			if err != nil {
				return err
			}
			filtered := make([]model.DeviceView, 0, len(views))
			for _, dv := range views {
				if group != "" && !strings.EqualFold(dv.Device.Group, group) {
					continue
				}
				if series != "" {
					if dv.Status == nil || !strings.EqualFold(dv.Status.NpuSeries, series) {
						continue
					}
				}
				if state != "" {
					stName := dv.Device.LastState
					if dv.Status != nil {
						stName = dv.Status.State
					}
					if !strings.EqualFold(stName, state) {
						continue
					}
				}
				if onlyIdle && (dv.Status == nil || !dv.Status.Online || dv.Status.CardIdle == 0) {
					continue
				}
				filtered = append(filtered, dv)
			}
			return a.emitSuccess(filtered, func(w io.Writer) {
				if len(filtered) == 0 {
					fmt.Fprintln(w, "暂无匹配设备")
					return
				}
				tw := newTable(w)
				fmt.Fprintln(tw, "NAME\tHOST\tSTATE\tSERIES\tCARDS(IDLE/TOTAL)\tMINE\tIDLE_FOR\tERROR")
				for _, dv := range filtered {
					stName := orDash(dv.Device.LastState)
					ser, cards, mine, idleFor, errTxt := "-", "-", "-", "-", orDash(dv.Device.LastError)
					if dv.Status != nil {
						stName = dv.Status.State
						ser = orDash(dv.Status.NpuSeries)
						cards = fmt.Sprintf("%d/%d", dv.Status.CardIdle, dv.Status.CardTotal)
						mine = strconv.Itoa(dv.Status.MineCards)
						if dv.Status.IdleSeconds > 0 {
							idleFor = formatDurationShort(dv.Status.IdleSeconds)
							if dv.Status.IdleUnreachableMiss > 0 {
								idleFor += fmt.Sprintf("(?%d)", dv.Status.IdleUnreachableMiss)
							}
						}
						errTxt = orDash(dv.Status.Error)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
						dv.Device.Name, dv.Device.Host, stName, ser, cards, mine, idleFor, errTxt)
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&onlyIdle, "idle", false, "只显示当前有空闲卡的在线设备")
	cmd.Flags().StringVar(&group, "group", "", "按分组筛选")
	cmd.Flags().StringVar(&series, "series", "", "按芯片系列筛选 (A2/A3/A5)")
	cmd.Flags().StringVar(&state, "state", "", "按状态筛选 (online/warning/offline)")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "先执行一次实时 SSH 巡检再返回")
	return cmd
}

func (a *App) cmdShow() *cobra.Command {
	var refresh bool
	cmd := &cobra.Command{
		Use:   "show <device>",
		Short: "查看单台设备的 NPU 卡、进程、容器和磁盘详情",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var dv model.DeviceView
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				dev, err := c.FindDevice(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "运行 npudash ls 查看已有设备", err)
				}
				if refresh {
					_, _ = c.RefreshDevice(dev.ID)
				}
				boot, err := c.Bootstrap()
				if err != nil {
					return err
				}
				for _, item := range boot.Devices {
					if item.Device.ID == dev.ID {
						dv = item
						break
					}
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				path := "/api/devices/" + url.PathEscape(args[0])
				if refresh {
					path += "?refresh=1"
					if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodGet, path, nil, &dv); err != nil {
						return err
					}
				} else if err := client.Do(http.MethodGet, path, nil, &dv); err != nil {
					return err
				}
			}
			return a.emitSuccess(dv, func(w io.Writer) {
				fmt.Fprintf(w, "%s (%s@%s:%d) | 状态: %s | 免密: %v\n",
					dv.Device.Name, dv.Device.Username, dv.Device.Host, dv.Device.Port,
					orDash(dv.Device.LastState), dv.Device.KeyInstalled)
				if dv.Status == nil {
					fmt.Fprintln(w, "暂无巡检缓存，请运行 npudash refresh", dv.Device.Name)
					return
				}
				st := dv.Status
				fmt.Fprintf(w, "型号: %s (%s) | 卡: %d 空闲 / %d 总计 | 我的: %d | 内存: %d/%d MB | 负载: %.2f\n",
					orDash(st.NpuChip), orDash(st.NpuSeries), st.CardIdle, st.CardTotal, st.MineCards,
					st.MemUsedMB, st.MemTotalMB, st.Load1)
				if len(st.Cards) > 0 {
					tw := newTable(w)
					fmt.Fprintln(tw, "CARD\tHEALTH\tAICORE\tHBM(MB)\tTEMP\tPOWER\tSTATUS")
					for _, card := range st.Cards {
						flag := "idle"
						if card.Mine {
							flag = "mine"
						} else if card.Busy {
							flag = "busy"
						}
						fmt.Fprintf(tw, "%d\t%s\t%.0f%%\t%d/%d\t%.0fC\t%.1fW\t%s\n",
							card.Index, card.Health, card.AICorePct, card.HBMUsedMB, card.HBMTotalMB, card.TempC, card.PowerW, flag)
					}
					_ = tw.Flush()
				}
				if len(st.Processes) > 0 {
					fmt.Fprintln(w, "\n进程:")
					tw := newTable(w)
					fmt.Fprintln(tw, "CARD\tPID\tMEM(MB)\tOWNER\tNAME")
					for _, p := range st.Processes {
						fmt.Fprintf(tw, "%d\t%d\t%d\t%s\t%s\n", p.Card, p.PID, p.MemoryMB, orDash(p.Container), p.Name)
					}
					_ = tw.Flush()
				}
			})
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "实时巡检该设备")
	return cmd
}

func (a *App) cmdFree() *cobra.Command {
	var minCards int
	var series, group string
	var refresh bool

	cmd := &cobra.Command{
		Use:   "free",
		Short: "筛选当前有空闲 NPU 卡的可用服务器",
		RunE: func(_ *cobra.Command, _ []string) error {
			views, err := a.fetchDevices(refresh)
			if err != nil {
				return err
			}
			type freeNode struct {
				DeviceID    string `json:"deviceId"`
				Name        string `json:"name"`
				Host        string `json:"host"`
				Port        int    `json:"port"`
				Username    string `json:"username"`
				Group       string `json:"group,omitempty"`
				Series      string `json:"series,omitempty"`
				Chip        string `json:"chip,omitempty"`
				CardIdle    int    `json:"cardIdle"`
				CardTotal   int    `json:"cardTotal"`
				MineCards   int    `json:"mineCards"`
				IdleCards   []int  `json:"idleCards"`
				IdleSeconds int64  `json:"idleSeconds,omitempty"`
				CheckedAt   string `json:"checkedAt"`
			}
			var matches []freeNode
			for _, dv := range views {
				if dv.Status == nil || !dv.Status.Online || dv.Status.CardIdle < minCards {
					continue
				}
				if group != "" && !strings.EqualFold(dv.Device.Group, group) {
					continue
				}
				if series != "" && !strings.EqualFold(dv.Status.NpuSeries, series) {
					continue
				}
				var idleIDs []int
				for _, card := range dv.Status.Cards {
					if !card.Busy {
						idleIDs = append(idleIDs, card.Index)
					}
				}
				matches = append(matches, freeNode{
					DeviceID:    dv.Device.ID,
					Name:        dv.Device.Name,
					Host:        dv.Device.Host,
					Port:        dv.Device.Port,
					Username:    dv.Device.Username,
					Group:       dv.Device.Group,
					Series:      dv.Status.NpuSeries,
					Chip:        dv.Status.NpuChip,
					CardIdle:    dv.Status.CardIdle,
					CardTotal:   dv.Status.CardTotal,
					MineCards:   dv.Status.MineCards,
					IdleCards:   idleIDs,
					IdleSeconds: dv.Status.IdleSeconds,
					CheckedAt:   dv.Status.CheckedAt,
				})
			}
			return a.emitSuccess(matches, func(w io.Writer) {
				if len(matches) == 0 {
					fmt.Fprintln(w, "未找到满足空闲卡条件的在线设备")
					return
				}
				tw := newTable(w)
				fmt.Fprintln(tw, "NAME\tHOST\tSERIES\tIDLE/TOTAL\tIDLE_CARDS\tIDLE_FOR")
				for _, m := range matches {
					idleFor := "-"
					if m.IdleSeconds > 0 {
						idleFor = formatDurationShort(m.IdleSeconds)
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d\t%v\t%s\n",
						m.Name, m.Host, orDash(m.Series), m.CardIdle, m.CardTotal, m.IdleCards, idleFor)
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().IntVar(&minCards, "cards", 1, "最少需要空闲的卡数")
	cmd.Flags().StringVar(&series, "series", "", "按 NPU 系列筛选 (A2/A3/A5)")
	cmd.Flags().StringVar(&group, "group", "", "按设备分组筛选")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "先执行一次实时巡检")
	return cmd
}

func (a *App) cmdIdle() *cobra.Command {
	var hours int
	var series, group string
	cmd := &cobra.Command{
		Use:   "idle",
		Short: "查看设备连续空闲时长与窗口空闲排行",
		RunE: func(_ *cobra.Command, _ []string) error {
			var report model.IdleReport
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				report = c.IdleReport(hours)
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, fmt.Sprintf("/api/idle?hours=%d", hours), nil, &report); err != nil {
					return err
				}
			}
			if series != "" || group != "" {
				filtered := make([]model.IdleRankEntry, 0, len(report.Machines))
				for _, m := range report.Machines {
					if group != "" && !strings.EqualFold(m.Group, group) {
						continue
					}
					if series != "" && !strings.EqualFold(m.Series, series) {
						continue
					}
					filtered = append(filtered, m)
				}
				report.Machines = filtered
			}
			return a.emitSuccess(report, func(w io.Writer) {
				if len(report.Machines) == 0 {
					fmt.Fprintln(w, "暂无空闲统计数据")
					return
				}
				tw := newTable(w)
				fmt.Fprintf(tw, "NAME\tHOST\tSTATE\tCUR_IDLE\tMAX_IDLE(%dh)\tRATIO\tLAST_CONTAINER\n", report.WindowHours)
				for _, m := range report.Machines {
					cur := "-"
					if m.CurrentIdleSec != nil {
						cur = formatDurationShort(*m.CurrentIdleSec)
						if m.UnreachableMiss > 0 {
							cur += fmt.Sprintf("(?%d)", m.UnreachableMiss)
						}
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%.0f%%\t%s\n",
						m.Name, m.Host, m.State, cur, formatDurationShort(m.MaxIdleSeconds),
						m.IdleRatio*100, orDash(m.LastContainer))
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().IntVar(&hours, "hours", 168, "统计时间窗口（小时，默认 168 即 7 天）")
	cmd.Flags().StringVar(&series, "series", "", "按 NPU 系列筛选")
	cmd.Flags().StringVar(&group, "group", "", "按分组筛选")
	return cmd
}

func (a *App) cmdRefresh() *cobra.Command {
	return &cobra.Command{
		Use:   "refresh [device]",
		Short: "立即触发一次全量或单台设备的 SSH 巡检",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 {
				var st model.DeviceStatus
				if a.Direct {
					c, _, _, err := a.openDirect()
					if err != nil {
						return err
					}
					dev, err := c.FindDevice(args[0])
					if err != nil {
						return newCLIError("not_found", err.Error(), "", err)
					}
					st, err = c.RefreshDevice(dev.ID)
					if err != nil {
						return err
					}
				} else {
					client, _, err := a.daemonClient()
					if err != nil {
						return err
					}
					if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/devices/"+url.PathEscape(args[0])+"/refresh", nil, &st); err != nil {
						return err
					}
				}
				return a.emitSuccess(st, func(w io.Writer) {
					fmt.Fprintf(w, "%s (%s): %s | 空闲 %d/%d | %s\n",
						st.Name, st.Host, st.State, st.CardIdle, st.CardTotal, orDash(st.Error))
				})
			}

			var views []model.DeviceView
			if a.Direct {
				c, _, _, err := a.openDirect()
				if err != nil {
					return err
				}
				if _, err := c.RefreshAll(); err != nil {
					return err
				}
				boot, err := c.Bootstrap()
				if err != nil {
					return err
				}
				views = boot.Devices
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/refresh?wait=1", nil, &views); err != nil {
					return err
				}
			}
			return a.emitSuccess(views, func(w io.Writer) {
				fmt.Fprintf(w, "已完成 %d 台设备巡检\n", len(views))
			})
		},
	}
}
