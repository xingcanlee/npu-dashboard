package sshkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
)

var keyNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,80}$`)

// CreateKey generates an Ed25519 key pair named name in ~/.ssh, without a
// passphrase, so probes can load it whenever they run. The private key is
// written 0600 and the public one 0644; neither is ever overwritten.
func CreateKey(name, comment string) (model.SSHKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "id_ed25519"
	}
	name = strings.TrimSuffix(name, ".pub")
	if !keyNamePattern.MatchString(name) || name == "." || name == ".." {
		return model.SSHKey{}, errors.New("密钥文件名只能包含字母、数字、点、下划线和短横线")
	}
	dir, err := sshDir()
	if err != nil {
		return model.SSHKey{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return model.SSHKey{}, fmt.Errorf("创建 ~/.ssh 失败: %w", err)
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		return model.SSHKey{}, fmt.Errorf("密钥 %s 已存在，请换一个名称", name)
	}
	comment = strings.TrimSpace(comment)
	if comment == "" {
		comment = "npu-console"
	}
	comment = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, comment)
	if runes := []rune(comment); len(runes) > 120 {
		comment = string(runes[:120])
	}

	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return model.SSHKey{}, fmt.Errorf("生成密钥失败: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(private, comment)
	if err != nil {
		return model.SSHKey{}, fmt.Errorf("编码密钥失败: %w", err)
	}
	privatePEM := pem.EncodeToMemory(block)
	pub, err := ssh.NewPublicKey(private.Public())
	if err != nil {
		return model.SSHKey{}, fmt.Errorf("生成公钥失败: %w", err)
	}
	publicLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " " + comment + "\n"

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return model.SSHKey{}, fmt.Errorf("写入私钥失败: %w", err)
	}
	if _, err = f.Write(privatePEM); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("写入私钥失败: %w", err)
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("写入私钥失败: %w", err)
	}
	if err := ProtectPrivateFile(path); err != nil {
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("设置私钥访问权限失败: %w", err)
	}
	pubPath := path + ".pub"
	pubFile, err := os.OpenFile(pubPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("写入公钥失败: %w", err)
	}
	if _, err := pubFile.WriteString(publicLine); err != nil {
		_ = pubFile.Close()
		_ = os.Remove(pubPath)
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("写入公钥失败: %w", err)
	}
	if err := pubFile.Close(); err != nil {
		_ = os.Remove(pubPath)
		_ = os.Remove(path)
		return model.SSHKey{}, fmt.Errorf("写入公钥失败: %w", err)
	}
	info := InspectKey(path)
	info.Source = "created"
	if info.Error != "" {
		return model.SSHKey{}, errors.New(info.Error)
	}
	return info, nil
}
