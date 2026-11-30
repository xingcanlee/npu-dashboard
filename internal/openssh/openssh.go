// Package openssh reads existing OpenSSH profiles and runs them without
// password prompts. OpenSSH owns configuration precedence and identities.
package openssh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/model"
)

var aliasPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]+$`)

func DefaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ssh", "config")
}

func ValidateProfile(profile model.SSHProfile) error {
	if !aliasPattern.MatchString(profile.Alias) || strings.HasPrefix(profile.Alias, "-") {
		return errors.New("SSH 主机别名无效")
	}
	if !filepath.IsAbs(profile.ConfigPath) {
		return errors.New("SSH 配置需要使用绝对路径")
	}
	return nil
}

// Discover enumerates explicit Host aliases, then lets ssh -G resolve
// Host, Include and Match settings exactly as an ordinary SSH login does.
func Discover(ctx context.Context, path string) ([]model.SSHHost, error) {
	if strings.TrimSpace(path) == "" {
		path = DefaultPath()
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(home, ".ssh")
	if runtime.GOOS != "windows" && (path == "/etc/ssh" || strings.HasPrefix(path, "/etc/ssh/")) {
		base = "/etc/ssh"
	}
	aliases, err := readAliases(path, base, home, map[string]bool{}, 0)
	if err != nil {
		return nil, fmt.Errorf("无法读取 SSH 配置：%w", err)
	}
	seen := map[string]bool{}
	profiles := []model.SSHProfile{}
	for _, alias := range aliases {
		if seen[strings.ToLower(alias)] {
			continue
		}
		seen[strings.ToLower(alias)] = true
		profile := model.SSHProfile{Alias: alias, ConfigPath: path}
		if err := ValidateProfile(profile); err != nil {
			continue
		}
		profiles = append(profiles, profile)
	}
	hosts := make([]model.SSHHost, len(profiles))
	if len(profiles) > 0 {
		workers := model.DefaultOpenSSHConcurrency
		if workers > len(profiles) {
			workers = len(profiles)
		}
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i, profile := range profiles {
			wg.Add(1)
			go func(idx int, prof model.SSHProfile) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					hosts[idx] = model.SSHHost{Profile: prof, Error: commandError(ctx, "", ctx.Err()).Error()}
					return
				}
				host, err := Resolve(ctx, prof)
				if err != nil {
					host = model.SSHHost{Profile: prof, Error: err.Error()}
				}
				hosts[idx] = host
			}(i, profile)
		}
		wg.Wait()
	}
	sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].Profile.Alias < hosts[j].Profile.Alias })
	return hosts, nil
}

func Resolve(ctx context.Context, profile model.SSHProfile) (model.SSHHost, error) {
	if err := ValidateProfile(profile); err != nil {
		return model.SSHHost{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, stderr, err := invoke(ctx, "-G", "-F", profile.ConfigPath, "--", profile.Alias)
	if err != nil {
		return model.SSHHost{}, commandError(ctx, stderr, err)
	}
	host := model.SSHHost{Profile: profile, Port: 22}
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), " ")
		if !ok {
			continue
		}
		switch key {
		case "hostname":
			host.Host = strings.TrimSpace(value)
		case "user":
			host.Username = strings.TrimSpace(value)
		case "port":
			host.Port, _ = strconv.Atoi(strings.TrimSpace(value))
		case "identityfile":
			if host.IdentityFile == "" && value != "none" {
				host.IdentityFile = strings.TrimSpace(value)
			}
		}
	}
	if host.Host == "" || host.Username == "" || host.Port < 1 || host.Port > 65535 {
		return model.SSHHost{}, errors.New("SSH 配置未解析出有效的主机、用户或端口")
	}
	return host, scanner.Err()
}

func Run(ctx context.Context, profile model.SSHProfile, command string) (string, string, error) {
	if err := ValidateProfile(profile); err != nil {
		return "", "", err
	}
	// Preserve identities, agents and proxies, while keeping collection
	// noninteractive and disabling unrelated forwards and login commands.
	args := []string{"-T", "-n", "-a", "-x", "-F", profile.ConfigPath}
	for _, option := range []string{
		"BatchMode=yes", "NumberOfPasswordPrompts=0", "ConnectTimeout=10",
		"ConnectionAttempts=1", "StrictHostKeyChecking=yes", "UpdateHostKeys=no",
		"ClearAllForwardings=yes", "PermitLocalCommand=no", "RemoteCommand=none",
		"RequestTTY=no", "ControlPath=none", "LogLevel=ERROR",
	} {
		args = append(args, "-o", option)
	}
	args = append(args, "--", profile.Alias, command)
	out, stderr, err := invoke(ctx, args...)
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() != 255 && strings.TrimSpace(out) != "" {
			return out, stderr, nil
		}
		return out, stderr, commandError(ctx, stderr, err)
	}
	return out, stderr, nil
}

func invoke(ctx context.Context, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	hideWindow(cmd)
	cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func commandError(ctx context.Context, stderr string, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("未找到系统 OpenSSH 客户端，请安装后重试")
	}
	if ctx.Err() != nil {
		return fmt.Errorf("SSH 操作超时或已取消：%w", ctx.Err())
	}
	message := strings.TrimSpace(stderr)
	if message == "" {
		message = err.Error()
	}
	if strings.Contains(strings.ToLower(message), "host key verification failed") {
		return errors.New("主机指纹尚未信任或已变化，请先使用系统 ssh 确认该主机")
	}
	if strings.Contains(strings.ToLower(message), "permission denied") {
		return errors.New("免密登录未通过，请检查用户、密钥或 SSH Agent")
	}
	if strings.Contains(strings.ToLower(message), "bad owner or permissions") || strings.Contains(strings.ToLower(message), "bad permissions") {
		return errors.New("SSH 配置或密钥文件的访问权限不符合 OpenSSH 要求")
	}
	if at := strings.IndexByte(message, '\n'); at >= 0 {
		message = message[:at]
	}
	if len([]rune(message)) > 240 {
		message = string([]rune(message)[:240]) + "…"
	}
	return fmt.Errorf("系统 SSH：%s", message)
}

func readAliases(path, base, home string, seen map[string]bool, depth int) ([]string, error) {
	if depth > 16 {
		return nil, errors.New("SSH Include 嵌套过深")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	key := strings.ToLower(path)
	if seen[key] {
		return nil, nil
	}
	seen[key] = true
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var aliases []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		at := strings.IndexAny(line, " \t=")
		if at < 0 {
			continue
		}
		name := strings.ToLower(line[:at])
		if name != "host" && name != "include" {
			continue
		}
		values := splitArguments(strings.TrimLeft(line[at:], " \t="))
		for _, value := range values {
			if name == "host" {
				if !strings.ContainsAny(value, "*?![") {
					aliases = append(aliases, value)
				}
				continue
			}
			value = os.ExpandEnv(value)
			if strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
				value = filepath.Join(home, value[2:])
			}
			if !filepath.IsAbs(value) {
				value = filepath.Join(base, value)
			}
			matches, err := filepath.Glob(value)
			if err != nil {
				return nil, err
			}
			sort.Strings(matches)
			for _, included := range matches {
				if info, statErr := os.Stat(included); statErr == nil && info.IsDir() {
					continue
				}
				more, err := readAliases(included, base, home, seen, depth+1)
				if err != nil {
					return nil, err
				}
				aliases = append(aliases, more...)
			}
		}
	}
	return aliases, scanner.Err()
}

func splitArguments(line string) []string {
	var values []string
	var word strings.Builder
	quoted := false
	for _, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case r == '#' && !quoted:
			if word.Len() > 0 {
				values = append(values, word.String())
			}
			return values
		case (r == ' ' || r == '\t') && !quoted:
			if word.Len() > 0 {
				values = append(values, word.String())
				word.Reset()
			}
		default:
			word.WriteRune(r)
		}
	}
	if word.Len() > 0 {
		values = append(values, word.String())
	}
	return values
}
