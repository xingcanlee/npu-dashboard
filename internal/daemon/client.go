package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRequestTimeout = 30 * time.Second
	// LongRequestTimeout is used by CLI commands that wait on multi-node SSH
	// sweeps, key installation, or batch draft execution.
	LongRequestTimeout = 10 * time.Minute
)

// ConfigMismatchError reports that an existing daemon in configDir is bound to
// a different configuration file than expected.
type ConfigMismatchError struct {
	RunningConfigPath  string
	ExpectedConfigPath string
}

func (e *ConfigMismatchError) Error() string {
	return fmt.Sprintf("当前目录已有后台服务在运行（绑定配置 %s），与请求的 %s 不一致；请先执行 npudash stop、将不同配置放到独立目录，或改用 --direct",
		e.RunningConfigPath, e.ExpectedConfigPath)
}

// Client calls the local daemon HTTP API using the Bearer token from daemon.json.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewClient creates a daemon API client from a loaded State.
func NewClient(st State) *Client {
	return &Client{
		baseURL: "http://" + st.Addr,
		token:   st.Token,
		http:    &http.Client{},
	}
}

// Connect checks daemon.json, verifies expectedConfigPath matches when given,
// and confirms the daemon responds to /api/health.
func Connect(configDir, expectedConfigPath string) (*Client, State, error) {
	st, err := ReadState(configDir)
	if err != nil {
		return nil, State{}, err
	}
	if !ProcessAlive(st.PID) {
		RemoveState(configDir)
		return nil, State{}, errors.New("后台服务未运行")
	}
	if strings.TrimSpace(expectedConfigPath) != "" && strings.TrimSpace(st.ConfigPath) != "" && !SameConfigPath(st.ConfigPath, expectedConfigPath) {
		return nil, State{}, &ConfigMismatchError{
			RunningConfigPath:  st.ConfigPath,
			ExpectedConfigPath: expectedConfigPath,
		}
	}
	c := NewClient(st)
	hs, err := c.Health()
	if err != nil {
		return nil, State{}, err
	}
	if strings.TrimSpace(expectedConfigPath) != "" && strings.TrimSpace(hs.ConfigPath) != "" && !SameConfigPath(hs.ConfigPath, expectedConfigPath) {
		return nil, State{}, &ConfigMismatchError{
			RunningConfigPath:  hs.ConfigPath,
			ExpectedConfigPath: expectedConfigPath,
		}
	}
	return c, st, nil
}

// StartBackground launches `npudash daemon run` detached in the background and
// waits until /api/health is ready.
func StartBackground(exePath, configPath, configDir string, port int) (State, error) {
	if _, st, err := Connect(configDir, configPath); err == nil {
		return st, nil
	} else {
		var mismatch *ConfigMismatchError
		if errors.As(err, &mismatch) {
			return State{}, err
		}
	}
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return State{}, err
	}
	args := []string{"daemon", "run"}
	if port > 0 {
		args = append(args, "--port", strconv.Itoa(port))
	}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	var env []string
	if configPath != "" {
		env = append(os.Environ(), "NPUDASH_CONFIG="+configPath, "NPU_CONSOLE_CONFIG="+configPath)
	}

	logPath := filepath.Join(configDir, "daemon.log")
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	cmd, err := StartDetached(exePath, args, env, logFile)
	if logFile != nil {
		_ = logFile.Close()
	}
	if err != nil {
		return State{}, fmt.Errorf("启动后台服务失败: %w", err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if _, st, err := Connect(configDir, configPath); err == nil {
			return st, nil
		} else {
			var mismatch *ConfigMismatchError
			if errors.As(err, &mismatch) {
				return State{}, err
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return State{}, errors.New("后台服务启动超时，请查看 daemon.log")
}

// EnsureRunning returns a healthy daemon client, starting the background daemon
// when autoStart is true.
func EnsureRunning(exePath, configPath, configDir string, port int, autoStart bool) (*Client, State, error) {
	if c, st, err := Connect(configDir, configPath); err == nil {
		return c, st, nil
	} else {
		var mismatch *ConfigMismatchError
		if errors.As(err, &mismatch) {
			return nil, State{}, err
		}
	}
	if !autoStart {
		return nil, State{}, errors.New("后台服务未运行，请先执行 npudash start")
	}
	st, err := StartBackground(exePath, configPath, configDir, port)
	if err != nil {
		return nil, State{}, err
	}
	return NewClient(st), st, nil
}

// Stop stops the running daemon gracefully.
func Stop(configDir, expectedConfigPath string) error {
	c, st, err := Connect(configDir, expectedConfigPath)
	if err != nil {
		var mismatch *ConfigMismatchError
		if errors.As(err, &mismatch) {
			return err
		}
		RemoveState(configDir)
		return nil
	}
	var out map[string]any
	_ = c.Do(http.MethodPost, "/api/shutdown", nil, &out)

	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if !ProcessAlive(st.PID) {
			RemoveStateIfMatch(configDir, st.PID, st.Token)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("后台服务仍在处理活跃任务，等待退出超时；请稍后重试或查看 daemon.log")
}

// Health queries GET /api/health.
func (c *Client) Health() (HealthStatus, error) {
	var hs HealthStatus
	err := c.DoWithTimeout(5*time.Second, http.MethodGet, "/api/health", nil, &hs)
	return hs, err
}

// APIError is an error returned by the local daemon HTTP API.
type APIError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

func (e *APIError) Error() string { return e.Message }

// Do performs an authenticated JSON API call using the default request timeout.
func (c *Client) Do(method, path string, body any, out any) error {
	return c.DoWithTimeout(defaultRequestTimeout, method, path, body, out)
}

// DoWithTimeout performs an authenticated JSON API call with the given timeout
// (<=0 means no client-side timeout).
func (c *Client) DoWithTimeout(timeout time.Duration, method, path string, body any, out any) error {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return c.DoContext(ctx, method, path, body, out)
}

// DoContext performs an authenticated JSON API call bound to ctx and unwraps
// the `{ok, data, error}` envelope into out.
func (c *Client) DoContext(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var env struct {
		OK    bool            `json:"ok"`
		Data  json.RawMessage `json:"data"`
		Error *APIError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("解析服务响应失败 (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if !env.OK {
		if env.Error != nil {
			env.Error.Status = resp.StatusCode
			return env.Error
		}
		return fmt.Errorf("服务请求失败 (%d)", resp.StatusCode)
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return err
		}
	}
	return nil
}
