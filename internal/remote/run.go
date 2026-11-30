package remote

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// RunRemote runs a command over an established connection, gathering
// stdout and stderr. A non-zero exit status with useful output is not an
// error: some read-only probes report partial data that way (when npu-smi
// is absent, for example), so the caller's parser decides.
func RunRemote(ctx context.Context, client *ssh.Client, command string, timeout time.Duration) (string, string, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopClose := context.AfterFunc(runCtx, func() {
		_ = client.Close()
	})
	defer stopClose()

	session, err := client.NewSession()
	if err != nil {
		if runCtx.Err() != nil {
			return "", "", NewError("timeout", "远程命令超时", runCtx.Err())
		}
		return "", "", classifySSHError(err)
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	done := make(chan error, 1)
	go func() {
		done <- session.Run(command)
	}()
	select {
	case err := <-done:
		if err != nil {
			if runCtx.Err() != nil {
				return stdout.String(), stderr.String(), NewError("timeout", "远程命令超时", runCtx.Err())
			}
			var exitErr *ssh.ExitError
			if errors.As(err, &exitErr) && strings.TrimSpace(stdout.String()) != "" {
				return stdout.String(), stderr.String(), nil
			}
			return stdout.String(), stderr.String(), classifySSHError(err)
		}
		return stdout.String(), stderr.String(), nil
	case <-runCtx.Done():
		_ = session.Close()
		_ = client.Close()
		<-done
		return stdout.String(), stderr.String(), NewError("timeout", "远程命令超时", runCtx.Err())
	}
}

// TrimForUI keeps the first line of a remote message and caps its length,
// so a wall of server output never reaches the interface.
func TrimForUI(text string) string {
	text = strings.TrimSpace(text)
	text = strings.ReplaceAll(text, "\r", " ")
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	if len([]rune(text)) > 180 {
		return string([]rune(text)[:180]) + "…"
	}
	return text
}
