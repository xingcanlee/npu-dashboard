// Package remote is the SSH transport layer: dialing devices with the
// right authentication, running commands over the connection, and turning
// every failure into a message the interface can show.
package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
)

// ErrHostKeyMismatch reports that a host presented a different key than
// the one recorded at first contact. The connection is refused until the
// old fingerprint is cleared deliberately.
var ErrHostKeyMismatch = errors.New("SSH 主机密钥与首次记录不一致")

type sshError struct {
	Kind    string
	Message string
	Err     error
}

func (e *sshError) Error() string { return e.Message }
func (e *sshError) Unwrap() error { return e.Err }

// NewError wraps err with a kind (key, auth, network, timeout, hostkey,
// remote) and a message the user can act on.
func NewError(kind, message string, err error) error {
	return &sshError{Kind: kind, Message: message, Err: err}
}

// PasswordAuth returns the auth methods for a one-time password login:
// the password itself and keyboard-interactive, which some sshd setups
// require instead.
func PasswordAuth(password string) []ssh.AuthMethod {
	return []ssh.AuthMethod{
		ssh.Password(password),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}),
	}
}

// DialSSH connects to a device, refusing a host whose key differs from
// the fingerprint expected: the one recorded, unless a specific one is
// given. It returns the client and the fingerprint the host presented.
func DialSSH(ctx context.Context, device model.Device, auth []ssh.AuthMethod, expectedFingerprint string, timeout time.Duration) (*ssh.Client, string, error) {
	client, _, fingerprint, err := dialSSHWithHostKey(ctx, device, auth, expectedFingerprint, timeout)
	return client, fingerprint, err
}

func dialSSHWithHostKey(ctx context.Context, device model.Device, auth []ssh.AuthMethod, expectedFingerprint string, timeout time.Duration) (*ssh.Client, ssh.PublicKey, string, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if expectedFingerprint == "" {
		expectedFingerprint = device.HostKeyFingerprint
	}
	address := net.JoinHostPort(device.Host, strconv.Itoa(device.Port))
	dialer := net.Dialer{Timeout: timeout, KeepAlive: 20 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, "", classifySSHError(err)
	}
	deadline := time.Now().Add(timeout)
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	_ = conn.SetDeadline(deadline)
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	captured := ""
	var capturedKey ssh.PublicKey
	config := &ssh.ClientConfig{
		User:    device.Username,
		Auth:    auth,
		Timeout: timeout,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			capturedKey = key
			captured = ssh.FingerprintSHA256(key)
			if expectedFingerprint != "" && captured != expectedFingerprint {
				return fmt.Errorf("%w：首次记录 %s，本次 %s", ErrHostKeyMismatch, expectedFingerprint, captured)
			}
			return nil
		},
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		_ = conn.Close()
		return nil, nil, captured, classifySSHError(err)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(clientConn, chans, reqs), capturedKey, captured, nil
}

func classifySSHError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrHostKeyMismatch) {
		return NewError("hostkey", "主机密钥已变化，连接已阻止。请确认设备重装或 IP 被重新分配后，再清除旧指纹并重新验证", err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return NewError("timeout", "连接超时，请检查网络或防火墙", err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return NewError("timeout", "连接超时，请检查网络或防火墙", err)
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "unable to authenticate"),
		strings.Contains(low, "no supported methods remain"),
		strings.Contains(low, "permission denied"):
		return NewError("auth", "认证失败：请先配置免密密钥，或检查用户名与密码", err)
	case strings.Contains(low, "connection refused"):
		return NewError("network", "SSH 端口拒绝连接，请确认 sshd 已启动且端口正确", err)
	case strings.Contains(low, "no route to host"), strings.Contains(low, "network is unreachable"):
		return NewError("network", "网络不可达，请检查 IP、路由和 VPN", err)
	case strings.Contains(low, "i/o timeout"), strings.Contains(low, "connection timed out"):
		return NewError("timeout", "连接超时，请检查网络或防火墙", err)
	case strings.Contains(low, "no such host"), strings.Contains(low, "server misbehaving"):
		return NewError("network", "主机名无法解析", err)
	case strings.Contains(low, "connection reset"):
		return NewError("network", "连接被设备重置", err)
	case strings.Contains(low, "handshake failed"):
		return NewError("network", "SSH 握手失败，设备协议可能不兼容", err)
	default:
		return NewError("network", "SSH 连接失败", err)
	}
}

// ErrorKind classifies an error from this package, "unknown" for the rest.
func ErrorKind(err error) string {
	var se *sshError
	if errors.As(err, &se) {
		return se.Kind
	}
	return "unknown"
}

// FriendlyError returns the message a user can act on, the wrapped one
// from this package or the error itself.
func FriendlyError(err error) string {
	if err == nil {
		return ""
	}
	var se *sshError
	if errors.As(err, &se) {
		return se.Message
	}
	return err.Error()
}
