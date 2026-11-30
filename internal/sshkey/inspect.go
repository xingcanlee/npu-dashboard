package sshkey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
)

// InspectKey reads a private key file and describes it. A key that cannot
// be used is described with its error rather than rejected, so the
// interface can show why.
func InspectKey(path string) model.SSHKey {
	info := model.SSHKey{
		ID:     keyID(path),
		Name:   filepath.Base(path),
		Path:   path,
		Exists: true,
		Type:   "unknown",
	}
	data, err := os.ReadFile(path)
	if err != nil {
		info.Error = "无法读取私钥"
		return info
	}
	privateKey, err := ssh.ParsePrivateKey(data)
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			info.Encrypted = true
			info.Error = "私钥已加密，应用暂不支持密码短语"
			if pub, pubErr := readPublicKeyFile(path + ".pub"); pubErr == nil {
				info.PublicKey = pub
				info.Fingerprint, info.Comment, info.Type = describePublicKey(pub)
			}
			return info
		}
		info.Error = "不是受支持的 OpenSSH 私钥"
		return info
	}
	info.Type = privateKey.PublicKey().Type()
	info.Fingerprint = ssh.FingerprintSHA256(privateKey.PublicKey())
	if pub, pubErr := readPublicKeyFile(path + ".pub"); pubErr == nil {
		pubFingerprint, pubComment, _ := describePublicKey(pub)
		if pubFingerprint == info.Fingerprint {
			info.PublicKey = pub
			info.Comment = pubComment
		}
	}
	if info.PublicKey == "" {
		info.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(privateKey.PublicKey())))
	}
	return info
}

func readPublicKeyFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key, comment, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	if comment != "" {
		line += " " + comment
	}
	return line, nil
}

func describePublicKey(text string) (fingerprint, comment, keyType string) {
	key, keyComment, _, _, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil {
		return "", "", "unknown"
	}
	return ssh.FingerprintSHA256(key), keyComment, key.Type()
}

// KeyByPath validates that path names a usable private key and describes
// it.
func KeyByPath(path string) (model.SSHKey, error) {
	path, err := model.ValidateKeyPath(path)
	if err != nil {
		return model.SSHKey{}, err
	}
	if path == "" {
		return model.SSHKey{}, errors.New("请选择 SSH 私钥")
	}
	info := InspectKey(path)
	if info.Encrypted {
		return model.SSHKey{}, errors.New(info.Error)
	}
	if info.Error != "" {
		return model.SSHKey{}, errors.New(info.Error)
	}
	return info, nil
}

func keyID(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return "key-" + hex.EncodeToString(sum[:6])
}
