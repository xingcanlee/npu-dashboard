package openssh

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrKnownHostConflict reports that ~/.ssh/known_hosts already binds the same
// host and key algorithm to a different public key.
var ErrKnownHostConflict = errors.New("系统 known_hosts 中已存在同主机同算法但不同的公钥，未自动覆盖")

var knownHostsMu sync.Mutex

// DefaultKnownHostsPath returns ~/.ssh/known_hosts under the current user's home directory.
func DefaultKnownHostsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("无法获取用户主目录: %w", err)
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

// KnownHostPattern formats host and port into OpenSSH's canonical known_hosts address.
func KnownHostPattern(host string, port int) string {
	trimmed := strings.TrimSpace(host)
	if port <= 0 {
		port = 22
	}
	return knownhosts.Normalize(net.JoinHostPort(trimmed, strconv.Itoa(port)))
}

// EnsureKnownHost records pubKey for host:port in ~/.ssh/known_hosts if not already present.
func EnsureKnownHost(host string, port int, pubKey ssh.PublicKey) error {
	path, err := DefaultKnownHostsPath()
	if err != nil {
		return err
	}
	return EnsureKnownHostAt(path, host, port, pubKey)
}

// EnsureKnownHostAt records pubKey for host:port in path if not already present.
// It is idempotent and refuses to overwrite an existing different key of the same type.
func EnsureKnownHostAt(path, host string, port int, pubKey ssh.PublicKey) error {
	if strings.TrimSpace(host) == "" {
		return errors.New("主机地址不能为空")
	}
	if pubKey == nil {
		return errors.New("主机公钥不能为空")
	}
	targetAddr := KnownHostPattern(host, port)

	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	raw, mode, err := readKnownHostsFile(path)
	if err != nil {
		return err
	}

	if len(raw) > 0 {
		lines := strings.Split(string(raw), "\n")
		for idx, rawLine := range lines {
			line := strings.TrimSuffix(rawLine, "\r")
			if idx == 0 {
				line = strings.TrimPrefix(line, "\ufeff")
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "@") {
				continue
			}
			_, hosts, existingKey, _, _, parseErr := ssh.ParseKnownHosts([]byte(trimmed))
			if parseErr != nil || existingKey == nil {
				continue
			}
			matched := false
			for _, tok := range hosts {
				if matchKnownHostToken(tok, targetAddr) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			if bytes.Equal(existingKey.Marshal(), pubKey.Marshal()) {
				return nil
			}
			if existingKey.Type() == pubKey.Type() {
				return fmt.Errorf("%w (%s, %s)", ErrKnownHostConflict, targetAddr, pubKey.Type())
			}
		}
	}

	var buf bytes.Buffer
	buf.Grow(len(raw) + 256)
	buf.Write(raw)
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.WriteString(knownhosts.Line([]string{targetAddr}, pubKey))
	buf.WriteByte('\n')

	return writeKnownHostsAtomic(path, buf.Bytes(), mode)
}

// RemoveKnownHost removes entries matching host:port from ~/.ssh/known_hosts.
func RemoveKnownHost(host string, port int) error {
	path, err := DefaultKnownHostsPath()
	if err != nil {
		return err
	}
	return RemoveKnownHostAt(path, host, port)
}

// RemoveKnownHostAt removes entries matching host:port from path while leaving
// unrelated hosts, comments, and markers intact.
func RemoveKnownHostAt(path, host string, port int) error {
	if strings.TrimSpace(host) == "" {
		return errors.New("主机地址不能为空")
	}
	targetAddr := KnownHostPattern(host, port)

	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	raw, mode, err := readKnownHostsFile(path)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}

	content := string(raw)
	hadTrailingNewline := strings.HasSuffix(content, "\n")
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")

	keptLines := make([]string, 0, len(lines))
	changed := false
	for idx, rawLine := range lines {
		hasCR := strings.HasSuffix(rawLine, "\r")
		plain := strings.TrimSuffix(rawLine, "\r")
		parseLine := plain
		if idx == 0 {
			parseLine = strings.TrimPrefix(parseLine, "\ufeff")
		}
		trimmed := strings.TrimSpace(parseLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "@") {
			keptLines = append(keptLines, rawLine)
			continue
		}
		_, hosts, _, _, _, parseErr := ssh.ParseKnownHosts([]byte(trimmed))
		if parseErr != nil || len(hosts) == 0 {
			keptLines = append(keptLines, rawLine)
			continue
		}

		remainingHosts := make([]string, 0, len(hosts))
		lineMatched := false
		for _, tok := range hosts {
			if matchKnownHostToken(tok, targetAddr) {
				lineMatched = true
			} else {
				remainingHosts = append(remainingHosts, tok)
			}
		}
		if !lineMatched {
			keptLines = append(keptLines, rawLine)
			continue
		}
		changed = true
		if len(remainingHosts) == 0 {
			continue
		}

		rebuilt := replaceHostField(plain, strings.Join(remainingHosts, ","))
		if hasCR {
			rebuilt += "\r"
		}
		keptLines = append(keptLines, rebuilt)
	}

	if !changed {
		return nil
	}

	var out []byte
	if len(keptLines) > 0 {
		joined := strings.Join(keptLines, "\n")
		if hadTrailingNewline || len(keptLines) > 0 {
			joined += "\n"
		}
		out = []byte(joined)
	}
	return writeKnownHostsAtomic(path, out, mode)
}

func replaceHostField(line, newHosts string) string {
	trimmedLeft := strings.TrimLeft(line, " \t\ufeff")
	prefixLen := len(line) - len(trimmedLeft)
	end := strings.IndexAny(trimmedLeft, " \t")
	if end < 0 {
		return line[:prefixLen] + newHosts
	}
	return line[:prefixLen] + newHosts + trimmedLeft[end:]
}

func matchKnownHostToken(token, targetAddr string) bool {
	if token == "" || strings.HasPrefix(token, "!") || strings.ContainsAny(token, "*?") {
		return false
	}
	if strings.EqualFold(token, targetAddr) {
		return true
	}
	if strings.HasPrefix(token, "|1|") {
		return matchHashedHost(token, targetAddr)
	}
	return false
}

func matchHashedHost(token, targetAddr string) bool {
	rest := strings.TrimPrefix(token, "|1|")
	saltB64, hashB64, ok := strings.Cut(rest, "|")
	if !ok || saltB64 == "" || hashB64 == "" {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(hashB64)
	if err != nil {
		return false
	}
	for _, candidate := range []string{targetAddr, strings.ToLower(targetAddr)} {
		mac := hmac.New(sha1.New, salt)
		_, _ = mac.Write([]byte(candidate))
		if hmac.Equal(mac.Sum(nil), want) {
			return true
		}
	}
	return false
}

func readKnownHostsFile(path string) ([]byte, os.FileMode, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0o600, nil
	}
	if err != nil {
		return nil, 0, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o600
	}
	return raw, mode, nil
}

func writeKnownHostsAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建 .ssh 目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "known_hosts.tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFile(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
