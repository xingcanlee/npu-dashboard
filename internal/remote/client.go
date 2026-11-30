package remote

import (
	"context"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/openssh"
)

// Client is a read-only command connection, backed by a key or an
// existing OpenSSH profile. The probe does not need to know which.
type Client interface {
	Run(context.Context, string, time.Duration) (string, string, error)
	Close() error
}

func ConnectDevice(ctx context.Context, device model.Device) (Client, error) {
	if device.SSHProfile.Alias != "" {
		if err := openssh.ValidateProfile(device.SSHProfile); err != nil {
			return nil, err
		}
		return profileClient{device.SSHProfile}, nil
	}
	signer, err := LoadSigner(device.KeyPath)
	if err != nil {
		return nil, err
	}
	client, _, err := DialSSH(ctx, device, []ssh.AuthMethod{ssh.PublicKeys(signer)}, "", 12*time.Second)
	if err != nil {
		return nil, err
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = client.Close()
	})
	return keyClient{Client: client, stopCancel: stopCancel}, nil
}

type keyClient struct {
	*ssh.Client
	stopCancel func() bool
}

func (c keyClient) Run(ctx context.Context, command string, timeout time.Duration) (string, string, error) {
	return RunRemote(ctx, c.Client, command, timeout)
}

func (c keyClient) Close() error {
	if c.stopCancel != nil {
		c.stopCancel()
	}
	return c.Client.Close()
}

type profileClient struct{ profile model.SSHProfile }

func (c profileClient) Run(ctx context.Context, command string, timeout time.Duration) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return openssh.Run(ctx, c.profile, command)
}

func (c profileClient) Close() error { return nil }

func VerifyProfile(ctx context.Context, device model.Device) (KeyVerifyResult, error) {
	start := time.Now()
	out, _, err := openssh.Run(ctx, device.SSHProfile, "printf 'NPU_CONSOLE_AUTH_OK\\n'")
	if err != nil {
		return KeyVerifyResult{}, err
	}
	if strings.TrimSpace(out) != "NPU_CONSOLE_AUTH_OK" {
		return KeyVerifyResult{}, NewError("remote", "SSH 已连接，但登录验证未返回预期结果", nil)
	}
	return KeyVerifyResult{Latency: time.Since(start)}, nil
}
