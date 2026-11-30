// Package model holds the domain types shared across the console: the
// persistent description of devices, the settings, and the status a probe
// collects. It has no dependency on any other package of the app.
package model

// AppName and AppVersion identify the application across the CLI, daemon,
// and Web UI. AppVersion can be overridden at link time via -ldflags -X.
const AppName = "NPUDash"

var AppVersion = "2.2.0"

const (
	DefaultRefreshSeconds     = 30
	DefaultIdleAfterMinutes   = 15
	DefaultIdleRefreshSeconds = 3600 // 1 hour

	// IdleRefreshPaused pauses background polling while idle (wake on use only).
	IdleRefreshPaused = -1
	// IdleRefreshDisabled disables idle backoff and keeps active RefreshSeconds.
	IdleRefreshDisabled = -2

	UpdatePolicyNotify = "notify"
	UpdatePolicyAuto   = "auto"
	UpdatePolicyManual = "manual"

	UpdateProxyAuto   = "auto"
	UpdateProxySystem = "system"
	UpdateProxyDirect = "direct"

	DefaultMaxConcurrency     = 16
	MinMaxConcurrency         = 1
	MaxAllowedConcurrency     = 64
	DefaultBatchConcurrency   = 12
	DefaultOpenSSHConcurrency = 8
)

// Device is the persistent description of one NPU server. Passwords are
// never represented by this type.
type Device struct {
	SSHProfile         SSHProfile `json:"ssh_profile,omitzero"`
	ID                 string     `json:"id"`
	Name               string     `json:"name"`
	Host               string     `json:"host"`
	Port               int        `json:"port"`
	Username           string     `json:"username"`
	KeyPath            string     `json:"key_path,omitempty"`
	Group              string     `json:"group,omitempty"`
	Notes              string     `json:"notes,omitempty"`
	Enabled            bool       `json:"enabled"`
	KeyInstalled       bool       `json:"key_installed"`
	HostKeyFingerprint string     `json:"host_key_fingerprint,omitempty"`
	CreatedAt          string     `json:"created_at,omitempty"`
	LastVerifiedAt     string     `json:"last_verified_at,omitempty"`
	LastSeenAt         string     `json:"last_seen_at,omitempty"`
	LastState          string     `json:"last_state,omitempty"`
	LastError          string     `json:"last_error,omitempty"`
}

// DeviceInput is a device as the user edits it, before it is validated and
// stored.
type DeviceInput struct {
	SSHProfile SSHProfile `json:"sshProfile,omitzero"`
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Host       string     `json:"host"`
	Port       int        `json:"port"`
	Username   string     `json:"username"`
	KeyPath    string     `json:"keyPath"`
	Group      string     `json:"group"`
	Notes      string     `json:"notes"`
	Enabled    bool       `json:"enabled"`
}

// Settings are the user's preferences, persisted with the config.
type Settings struct {
	RefreshSeconds     int    `json:"refreshSeconds"`
	IdleAfterMinutes   int    `json:"idleAfterMinutes,omitempty"`
	IdleRefreshSeconds int    `json:"idleRefreshSeconds,omitempty"`
	MaxConcurrency     int    `json:"maxConcurrency,omitempty"`
	Port               int    `json:"port,omitempty"`
	MyKeywords         string `json:"myKeywords"`
	Theme              string `json:"theme"`
	DefaultKeyPath     string `json:"defaultKeyPath,omitempty"`
	UpdatePolicy       string `json:"updatePolicy,omitempty"`
	UpdateProxy        string `json:"updateProxy,omitempty"`
	IgnoredVersion     string `json:"ignoredVersion,omitempty"`
}

// SSHProfile keeps the original OpenSSH configuration as the authority
// for identities, agents and jump hosts; no credentials are copied.
type SSHProfile struct {
	Alias      string `json:"alias"`
	ConfigPath string `json:"configPath"`
}

type SSHHost struct {
	Profile      SSHProfile
	Host         string
	Port         int
	Username     string
	IdentityFile string
	Existing     bool
	Error        string
}

// Activity is one event of the audit trail.
type Activity struct {
	ID         string `json:"id"`
	Time       string `json:"time"`
	Kind       string `json:"kind"`
	DeviceID   string `json:"deviceId,omitempty"`
	DeviceName string `json:"deviceName,omitempty"`
	Message    string `json:"message"`
}

// SSHKey describes a local private key file: what it is, whether it can be
// used, and its public part.
type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"publicKey"`
	Comment     string `json:"comment"`
	Encrypted   bool   `json:"encrypted"`
	Exists      bool   `json:"exists"`
	Source      string `json:"source"`
	Error       string `json:"error,omitempty"`
}

// ChipStatus is one die of one NPU card, as npu-smi reports it.
type ChipStatus struct {
	Index      int     `json:"index"`
	Die        int     `json:"die"`
	Physical   int     `json:"physical"`
	Name       string  `json:"name"`
	Health     string  `json:"health"`
	PowerW     float64 `json:"powerW"`
	TempC      float64 `json:"tempC"`
	AICorePct  float64 `json:"aiCorePct"`
	HBMUsedMB  int     `json:"hbmUsedMB"`
	HBMTotalMB int     `json:"hbmTotalMB"`
}

// CardStatus aggregates the dies of one NPU card.
type CardStatus struct {
	Index      int     `json:"index"`
	Health     string  `json:"health"`
	TempC      float64 `json:"tempC"`
	PowerW     float64 `json:"powerW"`
	AICorePct  float64 `json:"aiCorePct"`
	HBMUsedMB  int     `json:"hbmUsedMB"`
	HBMTotalMB int     `json:"hbmTotalMB"`
	Busy       bool    `json:"busy"`
	Mine       bool    `json:"mine"`
	OtherBusy  bool    `json:"otherBusy"`
	Processes  int     `json:"processes"`
}

// NpuProcess is one process holding NPU memory.
type NpuProcess struct {
	Card      int    `json:"card"`
	Die       int    `json:"die"`
	PID       int    `json:"pid"`
	Name      string `json:"name"`
	MemoryMB  int    `json:"memoryMB"`
	Container string `json:"container,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Mine      bool   `json:"mine"`
}

// ContainerInfo is one container seen on a device.
type ContainerInfo struct {
	ID      string `json:"id"`
	ShortID string `json:"shortId"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Image   string `json:"image"`
	Source  string `json:"source,omitempty"`
	Running bool   `json:"running"`
	Mine    bool   `json:"mine"`
}

// DiskInfo is one mount of a device's df output.
type DiskInfo struct {
	Filesystem string `json:"filesystem"`
	Size       string `json:"size"`
	Used       string `json:"used"`
	Available  string `json:"available"`
	Percent    int    `json:"percent"`
	Mount      string `json:"mount"`
}

// DeviceStatus is everything one probe of a device collected.
type DeviceStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Username  string `json:"username"`
	Group     string `json:"group"`
	Enabled   bool   `json:"enabled"`
	State     string `json:"state"`
	Online    bool   `json:"online"`
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"errorKind,omitempty"`
	CheckedAt string `json:"checkedAt"`
	LatencyMS int64  `json:"latencyMs"`

	Hostname   string  `json:"hostname,omitempty"`
	OS         string  `json:"os,omitempty"`
	Kernel     string  `json:"kernel,omitempty"`
	Uptime     string  `json:"uptime,omitempty"`
	CPUCount   int     `json:"cpuCount"`
	Load1      float64 `json:"load1"`
	Load5      float64 `json:"load5"`
	Load15     float64 `json:"load15"`
	MemTotalMB int     `json:"memTotalMB"`
	MemUsedMB  int     `json:"memUsedMB"`

	NpuVersion   string   `json:"npuVersion,omitempty"`
	NpuName      string   `json:"npuName,omitempty"`
	NpuChip      string   `json:"npuChip,omitempty"`
	NpuSeries    string   `json:"npuSeries,omitempty"`
	NpuTflops    float64  `json:"npuTflops"`
	NpuLatencyMS int64    `json:"npuLatencyMs"`
	BoardID      string   `json:"boardId,omitempty"`
	HostProduct  string   `json:"hostProduct,omitempty"`
	Soc          string   `json:"soc,omitempty"`
	Problem      string   `json:"problem,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`

	CardTotal           int             `json:"cardTotal"`
	CardIdle            int             `json:"cardIdle"`
	CardBusy            int             `json:"cardBusy"`
	MineCards           int             `json:"mineCards"`
	OtherBusy           int             `json:"otherBusy"`
	IdleSince           string          `json:"idleSince,omitempty"`
	IdleSeconds         int64           `json:"idleSeconds,omitempty"`
	IdleUnreachableMiss int             `json:"idleUnreachableMiss,omitempty"`
	IdleLastOKAt        string          `json:"idleLastOkAt,omitempty"`
	Cards               []CardStatus    `json:"cards"`
	Chips               []ChipStatus    `json:"chips"`
	Processes           []NpuProcess    `json:"processes"`
	Containers          []ContainerInfo `json:"containers"`
	Disks               []DiskInfo      `json:"disks"`
}

// DeviceView is a device with its last status and the key it would use.
type DeviceView struct {
	Device Device        `json:"device"`
	Status *DeviceStatus `json:"status,omitempty"`
	Key    *SSHKey       `json:"key,omitempty"`
}

// Bootstrap is the complete state the interface starts from.
type Bootstrap struct {
	Version    string       `json:"version"`
	Devices    []DeviceView `json:"devices"`
	Keys       []SSHKey     `json:"keys"`
	Settings   Settings     `json:"settings"`
	Activity   []Activity   `json:"activity"`
	ConfigPath string       `json:"configPath"`
	HomeDir    string       `json:"homeDir"`
}

// ConnectionResult reports a key installation or verification attempt.
type ConnectionResult struct {
	OK          bool       `json:"ok"`
	Message     string     `json:"message"`
	Fingerprint string     `json:"fingerprint,omitempty"`
	Device      DeviceView `json:"device"`
}
