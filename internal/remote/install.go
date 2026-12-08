package remote

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
	"npu-dashboard/internal/sshkey"
)

// KeyVerifyResult is what a successful key verification learned: the host
// key fingerprint (and public key) to record, and how long the round trip took.
type KeyVerifyResult struct {
	Fingerprint string
	HostKey     ssh.PublicKey
	Latency     time.Duration
}

// LoadSigner reads and caches the private key at path as an ssh.Signer.
func LoadSigner(path string) (ssh.Signer, error) {
	signer, err := sshkey.LoadSigner(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, NewError("key", "SSH 私钥不存在", err)
		}
		return nil, NewError("key", err.Error(), err)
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
	client, hostKey, fingerprint, err := dialSSHWithHostKey(ctx, device, []ssh.AuthMethod{ssh.PublicKeys(signer)}, expectedFingerprint, 8*time.Second)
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
	return KeyVerifyResult{Fingerprint: fingerprint, HostKey: hostKey, Latency: time.Since(start)}, nil
}

type trackingSigner struct {
	path   string
	signer ssh.Signer
	onSign func(path string)
}

func (t *trackingSigner) PublicKey() ssh.PublicKey {
	return t.signer.PublicKey()
}

func (t *trackingSigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	if t.onSign != nil {
		t.onSign(t.path)
	}
	return t.signer.Sign(rand, data)
}

func (t *trackingSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	if t.onSign != nil {
		t.onSign(t.path)
	}
	if as, ok := t.signer.(ssh.AlgorithmSigner); ok {
		return as.SignWithAlgorithm(rand, data, algorithm)
	}
	return t.signer.Sign(rand, data)
}

// VerifyKeysConnection tries multiple candidate private keys in batches of up
// to 4 per SSH handshake, returning the verification result and the key path
// that succeeded.
func VerifyKeysConnection(ctx context.Context, device model.Device, keyPaths []string, expectedFingerprint string) (KeyVerifyResult, string, error) {
	if len(keyPaths) == 0 {
		return KeyVerifyResult{}, "", NewError("key", "未发现可用 SSH 私钥，请选择密钥或创建新密钥", nil)
	}
	if len(keyPaths) == 1 {
		res, err := VerifyKeyConnection(ctx, device, keyPaths[0], expectedFingerprint)
		return res, keyPaths[0], err
	}

	type loadedKey struct {
		path   string
		signer ssh.Signer
	}
	loaded := make([]loadedKey, 0, len(keyPaths))
	var lastKeyErr error
	for _, p := range keyPaths {
		s, err := LoadSigner(p)
		if err != nil {
			lastKeyErr = err
			continue
		}
		loaded = append(loaded, loadedKey{path: p, signer: s})
	}
	if len(loaded) == 0 {
		if lastKeyErr != nil {
			return KeyVerifyResult{}, "", lastKeyErr
		}
		return KeyVerifyResult{}, "", NewError("key", "未发现可用 SSH 私钥，请选择密钥或创建新密钥", nil)
	}

	const maxKeysPerDial = 4
	var lastErr error
	for startIdx := 0; startIdx < len(loaded); startIdx += maxKeysPerDial {
		endIdx := startIdx + maxKeysPerDial
		if endIdx > len(loaded) {
			endIdx = len(loaded)
		}
		batch := loaded[startIdx:endIdx]

		var mu sync.Mutex
		matchedPath := ""
		signers := make([]ssh.Signer, 0, len(batch))
		for _, item := range batch {
			signers = append(signers, &trackingSigner{
				path:   item.path,
				signer: item.signer,
				onSign: func(p string) {
					mu.Lock()
					matchedPath = p
					mu.Unlock()
				},
			})
		}

		attemptStart := time.Now()
		client, hostKey, fingerprint, err := dialSSHWithHostKey(ctx, device, []ssh.AuthMethod{ssh.PublicKeys(signers...)}, expectedFingerprint, 8*time.Second)
		if err != nil {
			lastErr = err
			kind := ErrorKind(err)
			if kind != "auth" && kind != "key" {
				return KeyVerifyResult{}, "", err
			}
			continue
		}
		stdout, stderr, runErr := RunRemote(ctx, client, "printf 'NPU_CONSOLE_AUTH_OK\\n'", 8*time.Second)
		_ = client.Close()
		if runErr != nil {
			if strings.TrimSpace(stderr) != "" {
				return KeyVerifyResult{}, "", NewError("remote", "已登录但测试命令执行失败", runErr)
			}
			return KeyVerifyResult{}, "", runErr
		}
		if strings.TrimSpace(stdout) != "NPU_CONSOLE_AUTH_OK" {
			return KeyVerifyResult{}, "", NewError("remote", "已连接，但未收到登录验证结果", nil)
		}
		mu.Lock()
		picked := matchedPath
		mu.Unlock()
		if picked == "" {
			picked = batch[0].path
		}
		return KeyVerifyResult{Fingerprint: fingerprint, HostKey: hostKey, Latency: time.Since(attemptStart)}, picked, nil
	}

	if lastErr != nil {
		return KeyVerifyResult{}, "", lastErr
	}
	return KeyVerifyResult{}, "", NewError("auth", "认证失败：请先配置免密密钥，或检查用户名与密码", nil)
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
	client, hostKey, fingerprint, err := dialSSHWithHostKey(ctx, device, PasswordAuth(password), "", 15*time.Second)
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
	if verified.HostKey == nil {
		verified.HostKey = hostKey
	}
	return verified, nil
}
