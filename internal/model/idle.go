package model

// IdleRankEntry represents one machine's idle statistics over a query window.
type IdleRankEntry struct {
	DeviceID          string      `json:"deviceId"`
	Name              string      `json:"name"`
	Host              string      `json:"host"`
	Port              int         `json:"port"`
	Username          string      `json:"username"`
	KeyPath           string      `json:"keyPath,omitempty"`
	SSHProfile        *SSHProfile `json:"sshProfile,omitempty"`
	Group             string      `json:"group,omitempty"`
	Series            string   `json:"series,omitempty"`
	CardTotal         int      `json:"cardTotal"`
	CardIdle          int      `json:"cardIdle"`
	CardBusy          int      `json:"cardBusy"`
	MineCards         int      `json:"mineCards"`
	OtherBusy         int      `json:"otherBusy"`
	State             string   `json:"state"` // idle, busy, offline, unknown
	Online            bool     `json:"online"`
	CurrentIdleSec    *int64   `json:"currentIdleSeconds"`
	IdleSince         string   `json:"idleSince,omitempty"`
	MaxIdleSeconds    int64    `json:"maxIdleSeconds"`
	TotalIdleSeconds  int64    `json:"totalIdleSeconds"`
	ObservedSeconds   int64    `json:"observedSeconds"`
	IdleRatio         float64  `json:"idleRatio"`
	LastBusyAt        string   `json:"lastBusyAt,omitempty"`
	LastContainer     string   `json:"lastContainer,omitempty"`
	CurrentContainers []string `json:"currentContainers,omitempty"`
	UnreachableMiss   int      `json:"unreachableMiss,omitempty"`
	LastOKAt          string   `json:"lastOkAt,omitempty"`
}

// IdleReport is the aggregated idle-ranking response for a time window.
type IdleReport struct {
	WindowHours int             `json:"windowHours"`
	GeneratedAt string          `json:"generatedAt"`
	Machines    []IdleRankEntry `json:"machines"`
}
