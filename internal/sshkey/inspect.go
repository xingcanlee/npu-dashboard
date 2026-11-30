package sshkey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"npu-dashboard/internal/model"
)

type cachedKeyEntry struct {
	privSize    int64
	privModTime time.Time
	pubExists   bool
	pubSize     int64
	pubModTime  time.Time
	info        model.SSHKey
	signer      ssh.Signer
}

var (
	inspectCacheMu sync.RWMutex
	inspectCache   = map[string]cachedKeyEntry{}
)

func cacheKeyForPath(path string) string {
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func statPubFile(path string) (exists bool, size int64, modTime time.Time) {
	st, err := os.Stat(path + ".pub")
	if err != nil || !st.Mode().IsRegular() {
		return false, 0, time.Time{}
	}
	return true, st.Size(), st.ModTime()
}

// InspectKey reads a private key file and describes it. A key that cannot
// be used is described with its error rather than rejected, so the
// interface can show why. Results and parsed signers are cached by file stat
// metadata to avoid redundant disk reads and cryptographic parsing.
func InspectKey(path string) model.SSHKey {
	entry, _ := inspectOrLoad(path)
	return entry.info
}

// LoadSigner validates path and returns a cached unencrypted ssh.Signer.
func LoadSigner(path string) (ssh.Signer, error) {
	resolved, err := model.ValidateKeyPath(path)
	if err != nil {
		return nil, err
	}
	if resolved == "" {
		return nil, errors.New("请选择 SSH 私钥")
	}
	entry, statErr := inspectOrLoad(resolved)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, errors.New(entry.info.Error)
	}
	if entry.info.Encrypted {
		return nil, errors.New(entry.info.Error)
	}
	if entry.info.Error != "" {
		return nil, errors.New(entry.info.Error)
	}
	if entry.signer == nil {
		return nil, errors.New("无法解析 SSH 私钥")
	}
	return entry.signer, nil
}

func inspectOrLoad(path string) (cachedKeyEntry, error) {
	cKey := cacheKeyForPath(path)
	privStat, statErr := os.Stat(path)
	if statErr != nil || !privStat.Mode().IsRegular() {
		inspectCacheMu.Lock()
		delete(inspectCache, cKey)
		inspectCacheMu.Unlock()
		info := model.SSHKey{
			ID:     keyID(path),
			Name:   filepath.Base(path),
			Path:   path,
			Exists: statErr == nil,
			Type:   "unknown",
			Error:  "无法读取私钥",
		}
		if statErr != nil {
			return cachedKeyEntry{info: info}, statErr
		}
		return cachedKeyEntry{info: info}, errors.New("不是普通文件")
	}
	pubExists, pubSize, pubModTime := statPubFile(path)

	inspectCacheMu.RLock()
	cached, ok := inspectCache[cKey]
	inspectCacheMu.RUnlock()
	if ok &&
		cached.privSize == privStat.Size() &&
		cached.privModTime.Equal(privStat.ModTime()) &&
		cached.pubExists == pubExists &&
		cached.pubSize == pubSize &&
		cached.pubModTime.Equal(pubModTime) {
		return cached, nil
	}

	info := model.SSHKey{
		ID:     keyID(path),
		Name:   filepath.Base(path),
		Path:   path,
		Exists: true,
		Type:   "unknown",
	}
	var parsedSigner ssh.Signer
	data, err := os.ReadFile(path)
	if err != nil {
		info.Error = "无法读取私钥"
		return cachedKeyEntry{info: info}, err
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
		} else {
			info.Error = "不是受支持的 OpenSSH 私钥"
		}
	} else {
		parsedSigner = privateKey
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
	}

	entry := cachedKeyEntry{
		privSize:    privStat.Size(),
		privModTime: privStat.ModTime(),
		pubExists:   pubExists,
		pubSize:     pubSize,
		pubModTime:  pubModTime,
		info:        info,
		signer:      parsedSigner,
	}
	inspectCacheMu.Lock()
	inspectCache[cKey] = entry
	inspectCacheMu.Unlock()
	return entry, nil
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
