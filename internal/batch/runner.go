package batch

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"npu-dashboard/internal/config"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/model"
)

// ExecuteRows upserts rows into Console idempotently and optionally verifies /
// installs SSH keys using a bounded worker pool.
func ExecuteRows(ctx context.Context, c *console.Console, rows []Row, opts ExecuteOptions) model.BatchImportResult {
	res := model.BatchImportResult{
		Source:    opts.Source,
		DryRun:    opts.DryRun,
		SetupAuth: opts.SetupAuth,
		Total:     len(rows),
		Results:   make([]model.BatchImportRowResult, len(rows)),
	}
	if len(rows) == 0 {
		return res
	}
	if opts.DryRun {
		planned := map[string]bool{}
		for i, row := range rows {
			res.Results[i] = previewRow(c, row, opts, planned)
			if res.Results[i].OK {
				res.Succeeded++
			} else {
				res.Failed++
			}
		}
		return res
	}

	// Ensure default/fallback key upfront sequentially so concurrent workers don't race CreateKey.
	sharedKey := opts.DefaultKeyPath
	if opts.SetupAuth {
		needsKey := false
		for _, r := range rows {
			if r.Password != "" && r.KeyPath == "" {
				needsKey = true
				break
			}
		}
		if needsKey {
			if resolved, err := c.EnsureUsableKey(sharedKey); err == nil {
				sharedKey = resolved
			}
		}
	}

	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = model.DefaultBatchConcurrency
	}
	if concurrency > model.MaxAllowedConcurrency {
		concurrency = model.MaxAllowedConcurrency
	}
	if concurrency > len(rows) {
		concurrency = len(rows)
	}

	c.BeginBatch()
	defer func() { _ = c.EndBatch() }()

	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, row := range rows {
		wg.Add(1)
		go func(idx int, r Row) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res.Results[idx] = executeOne(ctx, c, r, sharedKey, opts)
		}(i, row)
	}
	wg.Wait()

	for _, item := range res.Results {
		if item.OK {
			res.Succeeded++
		} else {
			res.Failed++
		}
	}
	return res
}

func previewRow(c *console.Console, row Row, opts ExecuteOptions, planned map[string]bool) model.BatchImportRowResult {
	out := model.BatchImportRowResult{
		RowIndex:   row.RowIndex,
		Name:       row.Name,
		Host:       row.Host,
		Port:       row.Port,
		Username:   row.Username,
		Action:     "create",
		AuthStatus: "dry_run",
		OK:         true,
	}
	input := row.ToDeviceInput(opts.DefaultKeyPath)
	host, port, username, name, _, _, valErr := config.ValidateDeviceInput(input)
	if valErr != nil {
		out.Action = "failed"
		out.AuthStatus = "failed"
		out.OK = false
		out.ErrorKind = "validation"
		out.Error = valErr.Error()
		out.Hint = "请修正该行的主机、端口、用户名、名称、分组或备注后重试"
		return out
	}
	out.Host = host
	out.Port = port
	out.Username = username
	out.Name = name

	if strings.TrimSpace(input.KeyPath) != "" {
		if _, err := model.ValidateKeyPath(input.KeyPath); err != nil {
			out.Action = "failed"
			out.AuthStatus = "failed"
			out.OK = false
			out.ErrorKind = "key"
			out.Error = err.Error()
			out.Hint = "请检查 key_path 是否指向存在且可读的私钥文件"
			return out
		}
	}

	key := fmt.Sprintf("%s:%d", strings.ToLower(host), port)
	if existing, ok := c.FindDeviceByHostPort(host, port); ok {
		out.Action = "update"
		out.DeviceID = existing.ID
	} else if planned[key] {
		out.Action = "update"
	}
	planned[key] = true
	return out
}

func executeOne(ctx context.Context, c *console.Console, row Row, sharedKey string, opts ExecuteOptions) model.BatchImportRowResult {
	out := model.BatchImportRowResult{
		RowIndex: row.RowIndex,
		Name:     row.Name,
		Host:     row.Host,
		Port:     row.Port,
		Username: row.Username,
	}
	if ctx.Err() != nil {
		out.Action = "failed"
		out.AuthStatus = "failed"
		out.ErrorKind = "timeout"
		out.Error = "批量任务已取消或超时"
		return out
	}

	view, created, err := c.UpsertDeviceByHostPort(row.ToDeviceInput(sharedKey))
	if err != nil {
		out.Action = "failed"
		out.AuthStatus = "failed"
		out.ErrorKind = "validation"
		out.Error = err.Error()
		out.Hint = "请修正该行的主机、端口、用户名或私钥路径后重试"
		return out
	}
	out.DeviceID = view.Device.ID
	if created {
		out.Action = "created"
	} else {
		out.Action = "updated"
	}

	if !opts.SetupAuth {
		out.AuthStatus = "skipped"
		out.OK = true
		return out
	}

	// 1. Always try passwordless verification first. When a password is provided
	// for fallback installation, test only the target key (1 handshake) instead of
	// probing every key in ~/.ssh.
	var (
		verifyRes model.ConnectionResult
		verifyErr error
	)
	if row.Password != "" {
		targetKey := row.KeyPath
		if targetKey == "" {
			targetKey = sharedKey
		}
		verifyRes, verifyErr = c.VerifyDeviceWithKey(view.Device.ID, targetKey)
	} else {
		verifyRes, verifyErr = c.VerifyDevice(view.Device.ID)
	}
	if verifyErr == nil {
		out.AuthStatus = "verified"
		out.Fingerprint = verifyRes.Fingerprint
		out.OK = true
		return out
	}

	kind := console.ErrorKind(verifyErr)
	if kind == "hostkey" {
		out.AuthStatus = "failed"
		out.ErrorKind = "hostkey"
		out.Error = verifyErr.Error()
		out.Hint = fmt.Sprintf("主机指纹与记录不一致，请确认机器是否重装后运行: npudash auth reset-hostkey %s --yes", view.Device.Name)
		return out
	}

	if (kind == "auth" || kind == "key") && row.Password != "" {
		keyPath := row.KeyPath
		if keyPath == "" {
			keyPath = sharedKey
		}
		keyPath, keyErr := c.EnsureUsableKey(keyPath)
		if keyErr != nil {
			out.AuthStatus = "failed"
			out.ErrorKind = "key"
			out.Error = keyErr.Error()
			out.Hint = "请检查本地 SSH 密钥目录权限或手动指定 --key"
			return out
		}
		installRes, installErr := c.InstallKey(view.Device.ID, keyPath, row.Password)
		if installErr != nil {
			out.AuthStatus = "failed"
			out.ErrorKind = console.ErrorKind(installErr)
			out.Error = installErr.Error()
			out.Hint = hintForKind(out.ErrorKind, view.Device.Name)
			return out
		}
		out.AuthStatus = "installed"
		out.Fingerprint = installRes.Fingerprint
		out.OK = true
		return out
	}

	out.AuthStatus = "failed"
	out.ErrorKind = kind
	out.Error = verifyErr.Error()
	out.Hint = hintForKind(kind, view.Device.Name)
	return out
}

func hintForKind(kind, name string) string {
	switch kind {
	case "auth":
		return fmt.Sprintf("认证失败：请核对密码或运行 npudash auth setup %s 手动配置免密", name)
	case "key":
		return "本地私钥不可用，请检查密钥路径与权限"
	case "hostkey":
		return fmt.Sprintf("主机指纹变化，请确认无风险后运行 npudash auth reset-hostkey %s --yes", name)
	case "network", "timeout":
		return "请检查设备 IP、SSH 端口、网络连通性与防火墙"
	default:
		return "请检查设备 SSH 服务状态后重试"
	}
}
