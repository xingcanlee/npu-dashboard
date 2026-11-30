package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"npu-dashboard/internal/console"
	"npu-dashboard/internal/daemon"
)

// CLIError represents a structured CLI error with an error code and actionable hint.
type CLIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Err     error  `json:"-"`
}

func (e *CLIError) Error() string { return e.Message }
func (e *CLIError) Unwrap() error { return e.Err }

func newCLIError(code, msg, hint string, err error) *CLIError {
	return &CLIError{Code: code, Message: msg, Hint: hint, Err: err}
}

func toCLIError(err error) *CLIError {
	if err == nil {
		return nil
	}
	var ce *CLIError
	if errors.As(err, &ce) {
		return ce
	}
	var ae *daemon.APIError
	if errors.As(err, &ae) {
		code := ae.Code
		if code == "" {
			code = "daemon"
		}
		return &CLIError{Code: code, Message: ae.Message, Hint: ae.Hint, Err: err}
	}
	kind := console.ErrorKind(err)
	if kind == "unknown" || kind == "" {
		kind = "internal"
	}
	return &CLIError{Code: kind, Message: err.Error(), Err: err}
}

func (a *App) emitSuccess(data any, humanFn func(w io.Writer)) error {
	if a.JSON {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"ok":   true,
			"data": data,
		})
	}
	if humanFn != nil {
		humanFn(a.Stdout)
	}
	return nil
}

func (a *App) emitError(err error) {
	ce := toCLIError(err)
	if a.JSON {
		enc := json.NewEncoder(a.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":    false,
			"error": ce,
		})
		return
	}
	fmt.Fprintf(a.Stderr, "错误 [%s]: %s\n", ce.Code, ce.Message)
	if ce.Hint != "" {
		fmt.Fprintf(a.Stderr, "建议: %s\n", ce.Hint)
	}
}

func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
}

func formatDurationShort(sec int64) string {
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m := sec / 60
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	h := m / 60
	remM := m % 60
	if h < 24 {
		if remM == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, remM)
	}
	d := h / 24
	remH := h % 24
	if remH == 0 {
		return fmt.Sprintf("%dd", d)
	}
	return fmt.Sprintf("%dd%dh", d, remH)
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func init() {
	_ = os.Stdout
}
