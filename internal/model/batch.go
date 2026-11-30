package model

// DraftRowInput is one row submitted when creating or updating a batch draft.
// Passwords are stored locally in 0600 draft files and never returned in API views.
type DraftRowInput struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Group    string `json:"group,omitempty"`
	KeyPath  string `json:"keyPath,omitempty"`
	Password string `json:"password,omitempty"`
	Notes    string `json:"notes,omitempty"`
	Enabled  bool   `json:"enabled"`
}

// DraftRowView is the sanitized view of a draft row; it never carries passwords.
type DraftRowView struct {
	RowIndex    int    `json:"rowIndex"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Group       string `json:"group,omitempty"`
	KeyPath     string `json:"keyPath,omitempty"`
	HasPassword bool   `json:"hasPassword"`
	Notes       string `json:"notes,omitempty"`
	Enabled     bool   `json:"enabled"`
	LastStatus  string `json:"lastStatus,omitempty"` // ok, failed, skipped, ""
	LastError   string `json:"lastError,omitempty"`
	ErrorKind   string `json:"errorKind,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// ImportDraftSummary summarizes a persisted batch draft without exposing rows or secrets.
type ImportDraftSummary struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
	Status         string `json:"status"` // pending, partial, applied
	RowCount       int    `json:"rowCount"`
	PasswordCount  int    `json:"passwordCount"`
	SucceededCount int    `json:"succeededCount,omitempty"`
	FailedCount    int    `json:"failedCount,omitempty"`
	DefaultKeyPath string `json:"defaultKeyPath,omitempty"`
}

// ImportDraftDetail is the sanitized full view of a draft, safe for Agent and Web reads.
type ImportDraftDetail struct {
	ImportDraftSummary
	Rows       []DraftRowView    `json:"rows"`
	LastResult *BatchImportResult `json:"lastResult,omitempty"`
}

// BatchImportRowResult describes the outcome of processing one batch row.
type BatchImportRowResult struct {
	RowIndex        int    `json:"rowIndex"`
	Name            string `json:"name"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	Username        string `json:"username"`
	DeviceID        string `json:"deviceId,omitempty"`
	Action          string `json:"action"` // created, updated, skipped, failed
	AuthStatus      string `json:"authStatus"` // verified, installed, skipped, failed, dry_run
	Fingerprint     string `json:"fingerprint,omitempty"`
	PasswordWiped   bool   `json:"passwordWiped,omitempty"`
	OK              bool   `json:"ok"`
	Error           string `json:"error,omitempty"`
	ErrorKind       string `json:"errorKind,omitempty"`
	Hint            string `json:"hint,omitempty"`
}

// BatchImportResult is the aggregate result of a batch import or draft apply run.
type BatchImportResult struct {
	Source         string                 `json:"source"`
	DryRun         bool                   `json:"dryRun,omitempty"`
	SetupAuth      bool                   `json:"setupAuth"`
	Total          int                    `json:"total"`
	Succeeded      int                    `json:"succeeded"`
	Failed         int                    `json:"failed"`
	Skipped        int                    `json:"skipped"`
	PasswordsWiped int                    `json:"passwordsWiped"`
	FileDeleted    bool                   `json:"fileDeleted,omitempty"`
	Results        []BatchImportRowResult `json:"results"`
}
