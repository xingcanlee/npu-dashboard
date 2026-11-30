package remote

import (
	"context"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/sshkey"
)

// KeyVerifyResult is what a successful key verification learned: the host
// key fingerprint to record, and how long the round trip took.
type KeyVerifyResult struct {
	Fingerprint string
	Latency     time.Duration
}

// LoadSigner reads the private key at path and parses it into a signer.
func LoadSigner(path string) (ssh.Signer, error) {
	info, err := sshkey.KeyByPath(path)
	if err != nil {
		return nil, NewError("key", err.Error(), err)
	}
	if !info.Exists {
		return nil, NewError("key", "SSH 私钥不存在", os.ErrNotExist)
	}
	data, err := os.ReadFile(info.Path)
	if err != nil {
		return nil, NewError("key", "无法读取 SSH 私钥", err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, NewError("key", "SSH 私钥格式不受支持或已加密", err)
	}
	return signer, nil
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

// authorizedKeyCommand appends a public key to the account's
// authorized_keys exactly once, fixing the permissions on the way, and
// never overwrites what is there.
func authorizedKeyCommand(publicKey string) string {
	quoted := shellQuote(strings.TrimSpace(publicKey))
	return "umask 077; mkdir -p \"$HOME/.ssh\" || exit 2; " +
		"touch \"$HOME/.ssh/authorized_keys\" || exit 3; " +
		"grep -qxF -- " + quoted + " \"$HOME/.ssh/authorized_keys\" 2>/dev/null || " +
		"{ { [ ! -s \"$HOME/.ssh/authorized_keys\" ] || [ \"$(tail -c 1 \"$HOME/.ssh/authorized_keys\" | wc -l)\" -gt 0 ] || printf '\\n' >> \"$HOME/.ssh/authorized_keys\"; } && " +
		"printf '%s\\n' " + quoted + " >> \"$HOME/.ssh/authorized_keys\"; } || exit 4; " +
		"chmod 700 \"$HOME/.ssh\" 2>/dev/null; chmod 600 \"$HOME/.ssh/authorized_keys\" 2>/dev/null; " +
		"grep -qxF -- " + quoted + " \"$HOME/.ssh/authorized_keys\" >/dev/null 2>&1 && echo NPU_CONSOLE_KEY_OK"
}

// VerifyKeyConnection logs in with the key at keyPath and runs a command,
// proving the key works without a password.
func VerifyKeyConnection(ctx context.Context, device model.Device, keyPath, expectedFingerprint string) (KeyVerifyResult, error) {
	signer, err := LoadSigner(keyPath)
	if err != nil {
		return KeyVerifyResult{}, err
	}
	start := time.Now()
	client, fingerprint, err := DialSSH(ctx, device, []ssh.AuthMethod{ssh.PublicKeys(signer)}, expectedFingerprint, 12*time.Second)
	if err != nil {
		return KeyVerifyResult{}, err
	}
	defer client.Close()
	stdout, stderr, err := RunRemote(ctx, client, "printf 'NPU_CONSOLE_AUTH_OK\\n'", 8*time.Second)
	if err != nil {
		if strings.TrimSpace(stderr) != "" {
			return KeyVerifyResult{}, NewError("remote", "已登录但测试命令执行失败", err)
		}
		return KeyVerifyResult{}, err
	}
	if strings.TrimSpace(stdout) != "NPU_CONSOLE_AUTH_OK" {
		return KeyVerifyResult{}, NewError("remote", "已连接，但未收到登录验证结果", nil)
	}
	return KeyVerifyResult{Fingerprint: fingerprint, Latency: time.Since(start)}, nil
}

// InstallKeyWithPassword logs in once with a password, appends the public
// key of keyPath to the account's authorized_keys, and immediately
// verifies that key-based login works. The password is used for this
// session only and never stored.
func InstallKeyWithPassword(ctx context.Context, device model.Device, keyPath, password string) (KeyVerifyResult, error) {
	if strings.TrimSpace(password) == "" {
		return KeyVerifyResult{}, NewError("auth", "请输入该设备的登录密码", nil)
	}
	key, err := sshkey.KeyByPath(keyPath)
	if err != nil {
		return KeyVerifyResult{}, NewError("key", err.Error(), err)
	}
	if strings.TrimSpace(key.PublicKey) == "" {
		return KeyVerifyResult{}, NewError("key", "无法读取公钥", nil)
	}
	client, fingerprint, err := DialSSH(ctx, device, PasswordAuth(password), "", 15*time.Second)
	if err != nil {
		return KeyVerifyResult{}, err
	}
	stdout, stderr, runErr := RunRemote(ctx, client, authorizedKeyCommand(key.PublicKey), 20*time.Second)
	_ = client.Close()
	if runErr != nil {
		return KeyVerifyResult{}, runErr
	}
	if !strings.Contains(stdout, "NPU_CONSOLE_KEY_OK") {
		message := strings.TrimSpace(stderr)
		if message == "" {
			message = "目标账户无法写入 ~/.ssh/authorized_keys"
		}
		return KeyVerifyResult{}, NewError("remote", "公钥写入失败："+TrimForUI(message), nil)
	}

	verified, err := VerifyKeyConnection(ctx, device, key.Path, fingerprint)
	if err != nil {
		return KeyVerifyResult{}, NewError("verify", "公钥已追加，但免密验证未通过。请确认 sshd 允许 PublicKeyAuthentication", err)
	}
	if verified.Fingerprint == "" {
		verified.Fingerprint = fingerprint
	}
	return verified, nil
}
