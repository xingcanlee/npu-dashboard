package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"

	"npu-dashboard/internal/daemon"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
)

func (a *App) cmdDraft() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "draft",
		Short: "查看并执行网页端保存的批量配置草稿（不暴露明文密码）",
	}
	cmd.AddCommand(
		a.cmdDraftList(),
		a.cmdDraftShow(),
		a.cmdDraftApply(),
		a.cmdDraftRm(),
	)
	return cmd
}

func (a *App) cmdDraftList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出所有批量配置草稿摘要",
		RunE: func(_ *cobra.Command, _ []string) error {
			var list []model.ImportDraftSummary
			if a.Direct {
				_, ds, _, err := a.openDirect()
				if err != nil {
					return err
				}
				list, err = ds.List()
				if err != nil {
					return err
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/drafts", nil, &list); err != nil {
					return err
				}
			}
			return a.emitSuccess(list, func(w io.Writer) {
				if len(list) == 0 {
					fmt.Fprintln(w, "暂无批量配置草稿（可在 Web 控制台“批量配置”页填写并保存草稿）")
					return
				}
				tw := newTable(w)
				fmt.Fprintln(tw, "ID\tTITLE\tSTATUS\tROWS\tWITH_PWD\tOK/FAIL\tUPDATED")
				for _, d := range list {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d/%d\t%s\n",
						d.ID, d.Title, d.Status, d.RowCount, d.PasswordCount, d.SucceededCount, d.FailedCount, d.UpdatedAt)
				}
				_ = tw.Flush()
			})
		},
	}
}

func (a *App) cmdDraftShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <draft-id>",
		Short: "查看草稿明细（仅返回 hasPassword 标记，绝不输出密码）",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var detail model.ImportDraftDetail
			if a.Direct {
				_, ds, _, err := a.openDirect()
				if err != nil {
					return err
				}
				detail, err = ds.Get(args[0])
				if err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				if err := client.Do(http.MethodGet, "/api/drafts/"+url.PathEscape(args[0]), nil, &detail); err != nil {
					return err
				}
			}
			return a.emitSuccess(detail, func(w io.Writer) {
				fmt.Fprintf(w, "草稿 %s | %s | 状态=%s | 行数=%d\n",
					detail.ID, detail.Title, detail.Status, detail.RowCount)
				tw := newTable(w)
				fmt.Fprintln(tw, "ROW\tNAME\tHOST\tPORT\tUSER\tHAS_PWD\tLAST_STATUS\tERROR")
				for _, r := range detail.Rows {
					fmt.Fprintf(tw, "%d\t%s\t%s\t%d\t%s\t%v\t%s\t%s\n",
						r.RowIndex, r.Name, r.Host, r.Port, r.Username, r.HasPassword, orDash(r.LastStatus), orDash(r.LastError))
				}
				_ = tw.Flush()
			})
		},
	}
}

func (a *App) cmdDraftApply() *cobra.Command {
	var dryRun, noAuth, deleteAfter bool
	var concurrency int
	cmd := &cobra.Command{
		Use:   "apply <draft-id>",
		Short: "执行草稿导入并配置 SSH 免密（成功后自动清除临时密码）",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			var resp struct {
				Draft  model.ImportDraftDetail `json:"draft"`
				Result model.BatchImportResult `json:"result"`
			}
			if a.Direct || dryRun {
				c, ds, _, err := a.openDirect()
				if err != nil {
					return err
				}
				d, res, err := ds.Apply(context.Background(), args[0], c, draft.ApplyOptions{
					SetupAuth:   !noAuth,
					DryRun:      dryRun,
					DeleteAfter: deleteAfter,
					Concurrency: concurrency,
				})
				if err != nil {
					return err
				}
				resp.Draft = d
				resp.Result = res
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				setupAuth := !noAuth
				if err := client.DoWithTimeout(daemon.LongRequestTimeout, http.MethodPost, "/api/drafts/"+url.PathEscape(args[0])+"/apply", map[string]any{
					"setupAuth":   setupAuth,
					"dryRun":      dryRun,
					"deleteAfter": deleteAfter,
					"concurrency": concurrency,
				}, &resp); err != nil {
					return err
				}
			}
			return a.emitSuccess(resp, func(w io.Writer) {
				r := resp.Result
				fmt.Fprintf(w, "草稿 %s 执行完成: 总计 %d | 成功 %d | 失败 %d | 已清除密码 %d\n",
					resp.Draft.ID, r.Total, r.Succeeded, r.Failed, r.PasswordsWiped)
				tw := newTable(w)
				fmt.Fprintln(tw, "ROW\tNAME\tHOST\tACTION\tAUTH\tOK\tERROR")
				for _, item := range r.Results {
					fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%v\t%s\n",
						item.RowIndex, item.Name, item.Host, item.Action, item.AuthStatus, item.OK, orDash(item.Error))
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "仅预览执行动作")
	cmd.Flags().BoolVar(&noAuth, "no-auth", false, "仅写入设备清单，跳过 SSH 公钥部署与验证")
	cmd.Flags().BoolVar(&deleteAfter, "delete-after", false, "全部成功后删除草稿")
	cmd.Flags().IntVar(&concurrency, "concurrency", model.DefaultBatchConcurrency, "并发执行数")
	return cmd
}

func (a *App) cmdDraftRm() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <draft-id>",
		Short: "删除草稿文件",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if a.Direct {
				_, ds, _, err := a.openDirect()
				if err != nil {
					return err
				}
				if err := ds.Delete(args[0]); err != nil {
					return newCLIError("not_found", err.Error(), "", err)
				}
			} else {
				client, _, err := a.daemonClient()
				if err != nil {
					return err
				}
				var out map[string]any
				if err := client.Do(http.MethodDelete, "/api/drafts/"+url.PathEscape(args[0]), nil, &out); err != nil {
					return err
				}
			}
			return a.emitSuccess(map[string]any{"deleted": args[0]}, func(w io.Writer) {
				fmt.Fprintf(w, "已删除草稿 %s\n", args[0])
			})
		},
	}
}
