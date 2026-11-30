// Package draft persists web-authored batch onboarding drafts locally in
// 0600 files so Agent/CLI flows can confirm and execute them without reading
// plaintext passwords into LLM context.
package draft

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"npu-dashboard/internal/batch"
	"npu-dashboard/internal/console"
	"npu-dashboard/internal/model"
	"npu-dashboard/internal/sshkey"
)

var (
	safeIDRE         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	ErrDraftApplying = errors.New("草稿正在执行中，请等待执行完成后再修改或删除")
)

type storedRow struct {
	RowID      string `json:"rowId,omitempty"`
	RowIndex   int    `json:"rowIndex"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Group      string `json:"group,omitempty"`
	KeyPath    string `json:"keyPath,omitempty"`
	Password   string `json:"password,omitempty"`
	Notes      string `json:"notes,omitempty"`
	Enabled    bool   `json:"enabled"`
	LastStatus string `json:"lastStatus,omitempty"`
	LastError  string `json:"lastError,omitempty"`
	ErrorKind  string `json:"errorKind,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

type storedDraft struct {
	ID             string                   `json:"id"`
	Title          string                   `json:"title"`
	CreatedAt      string                   `json:"createdAt"`
	UpdatedAt      string                   `json:"updatedAt"`
	Revision       int64                    `json:"revision,omitempty"`
	Status         string                   `json:"status"` // pending, partial, applied
	DefaultKeyPath string                   `json:"defaultKeyPath,omitempty"`
	Rows           []storedRow              `json:"rows"`
	LastResult     *model.BatchImportResult `json:"lastResult,omitempty"`
}

// SaveRequest creates or updates a batch draft from the Web UI.
type SaveRequest struct {
	ID             string                `json:"id,omitempty"`
	Title          string                `json:"title"`
	DefaultKeyPath string                `json:"defaultKeyPath,omitempty"`
	Rows           []model.DraftRowInput `json:"rows"`
}

// ApplyOptions controls executing a draft against Console.
type ApplyOptions struct {
	SetupAuth   bool
	DryRun      bool
	Concurrency int
	DeleteAfter bool
}

// Store manages persisted drafts under <configDir>/drafts.
type Store struct {
	mu       sync.Mutex
	dir      string
	applying map[string]bool
}

// NewStore creates a draft store under <configDir>/drafts.
func NewStore(configDir string) (*Store, error) {
	dir := filepath.Join(configDir, "drafts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建草稿目录失败: %w", err)
	}
	return &Store{
		dir:      dir,
		applying: map[string]bool{},
	}, nil
}

// Dir returns the directory storing draft JSON files.
func (s *Store) Dir() string {
	return s.dir
}

// Save creates or updates a draft and returns its sanitized detail view.
func (s *Store) Save(req SaveRequest) (model.ImportDraftDetail, error) {
	if len(req.Rows) == 0 {
		return model.ImportDraftDetail{}, errors.New("草稿至少需要包含一行设备配置")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := model.Now()
	var doc storedDraft
	reqID := strings.TrimSpace(req.ID)
	if reqID != "" {
		if s.applying[reqID] {
			return model.ImportDraftDetail{}, ErrDraftApplying
		}
		existing, err := s.readLocked(reqID)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return model.ImportDraftDetail{}, err
			}
			doc = storedDraft{
				ID:        reqID,
				CreatedAt: now,
				Status:    "pending",
			}
		} else {
			doc = existing
		}
	} else {
		doc = storedDraft{
			ID:        model.NewID("draft"),
			CreatedAt: now,
			Status:    "pending",
		}
	}

	if !safeIDRE.MatchString(doc.ID) {
		return model.ImportDraftDetail{}, errors.New("草稿 ID 格式无效")
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = fmt.Sprintf("批量导入草稿 (%d 台)", len(req.Rows))
	}
	doc.Title = title
	doc.UpdatedAt = now
	doc.Revision++
	doc.DefaultKeyPath = strings.TrimSpace(req.DefaultKeyPath)
	doc.Status = "pending"
	doc.LastResult = nil

	usedRowIDs := make(map[string]bool, len(req.Rows))
	rows := make([]storedRow, 0, len(req.Rows))
	for i, r := range req.Rows {
		host := strings.TrimSpace(r.Host)
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = host
		}
		port := r.Port
		if port == 0 {
			port = 22
		}
		user := strings.TrimSpace(r.Username)
		if user == "" {
			user = "root"
		}
		pw := r.Password
		if pw == "__KEEP__" {
			pw = findPrevPassword(doc.Rows, host, port, user)
		}
		rowID := ""
		for _, prev := range doc.Rows {
			if prev.RowID != "" && !usedRowIDs[prev.RowID] && sameTarget(prev, host, port, user) {
				rowID = prev.RowID
				break
			}
		}
		if rowID == "" {
			rowID = fmt.Sprintf("%s-%d", model.NewID("row"), i+1)
		}
		usedRowIDs[rowID] = true
		rows = append(rows, storedRow{
			RowID:    rowID,
			RowIndex: i + 1,
			Name:     name,
			Host:     host,
			Port:     port,
			Username: user,
			Group:    strings.TrimSpace(r.Group),
			KeyPath:  strings.TrimSpace(r.KeyPath),
			Password: pw,
			Notes:    strings.TrimSpace(r.Notes),
			Enabled:  r.Enabled,
		})
	}
	doc.Rows = rows

	if err := s.writeLocked(doc); err != nil {
		return model.ImportDraftDetail{}, err
	}
	return toDetail(doc), nil
}

func sameTarget(r storedRow, host string, port int, username string) bool {
	return strings.EqualFold(r.Host, host) && r.Port == port && r.Username == username
}

func findPrevPassword(prev []storedRow, host string, port int, username string) string {
	for _, r := range prev {
		if sameTarget(r, host, port, username) {
			return r.Password
		}
	}
	return ""
}

// List returns sanitized summaries of all saved drafts, newest first.
func (s *Store) List() ([]model.ImportDraftSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := make([]model.ImportDraftSummary, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		doc, err := s.readLocked(id)
		if err != nil {
			continue
		}
		out = append(out, toSummary(doc))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// Get returns the sanitized detail view of a draft (never includes passwords).
func (s *Store) Get(id string) (model.ImportDraftDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	doc, err := s.readLocked(id)
	if err != nil {
		return model.ImportDraftDetail{}, err
	}
	return toDetail(doc), nil
}

// Delete removes a draft file from disk.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p, err := s.pathFor(id)
	if err != nil {
		return err
	}
	cleanID := strings.TrimSpace(id)
	if s.applying[cleanID] {
		return ErrDraftApplying
	}
	if err := os.Remove(p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("草稿不存在")
		}
		return err
	}
	return nil
}

// Apply executes a persisted draft through batch.ExecuteRows, wipes passwords
// for all succeeded rows immediately, and updates or deletes the draft.
func (s *Store) Apply(ctx context.Context, id string, c *console.Console, opts ApplyOptions) (model.ImportDraftDetail, model.BatchImportResult, error) {
	cleanID := strings.TrimSpace(id)
	s.mu.Lock()
	if !opts.DryRun && s.applying[cleanID] {
		s.mu.Unlock()
		return model.ImportDraftDetail{}, model.BatchImportResult{}, ErrDraftApplying
	}
	doc, err := s.readLocked(cleanID)
	if err != nil {
		s.mu.Unlock()
		return model.ImportDraftDetail{}, model.BatchImportResult{}, err
	}
	if !opts.DryRun {
		s.applying[cleanID] = true
		defer func() {
			s.mu.Lock()
			delete(s.applying, cleanID)
			s.mu.Unlock()
		}()
	}
	snapRows := append([]storedRow(nil), doc.Rows...)
	s.mu.Unlock()

	rows := make([]batch.Row, 0, len(snapRows))
	for _, r := range snapRows {
		rows = append(rows, batch.Row{
			RowIndex: r.RowIndex,
			Name:     r.Name,
			Host:     r.Host,
			Port:     r.Port,
			Username: r.Username,
			Group:    r.Group,
			KeyPath:  r.KeyPath,
			Password: r.Password,
			Notes:    r.Notes,
			Enabled:  r.Enabled,
		})
	}

	res := batch.ExecuteRows(ctx, c, rows, batch.ExecuteOptions{
		Source:         "draft:" + doc.ID,
		DefaultKeyPath: doc.DefaultKeyPath,
		SetupAuth:      opts.SetupAuth,
		DryRun:         opts.DryRun,
		Concurrency:    opts.Concurrency,
		WipePasswords:  true,
		DeleteAfter:    opts.DeleteAfter,
	})

	if opts.DryRun {
		return toDetail(doc), res, nil
	}

	return s.finishApply(cleanID, doc, snapRows, res, opts)
}

func (s *Store) finishApply(id string, doc storedDraft, snapRows []storedRow, res model.BatchImportResult, opts ApplyOptions) (model.ImportDraftDetail, model.BatchImportResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	latest, rErr := s.readLocked(id)
	if rErr != nil {
		if errors.Is(rErr, os.ErrNotExist) {
			// Draft was deleted concurrently; never resurrect it.
			return toDetail(doc), res, nil
		}
		return toDetail(doc), res, rErr
	}
	doc = latest

	matched := make([]bool, len(doc.Rows))
	wiped := 0
	for idx, rr := range res.Results {
		if idx >= len(snapRows) {
			continue
		}
		snap := snapRows[idx]
		rowIdx := findMatchingRowIndex(doc.Rows, matched, snap)
		if rowIdx < 0 {
			continue
		}
		matched[rowIdx] = true
		if !sameTarget(doc.Rows[rowIdx], snap.Host, snap.Port, snap.Username) {
			continue
		}
		if rr.OK {
			doc.Rows[rowIdx].LastStatus = "ok"
			doc.Rows[rowIdx].LastError = ""
			doc.Rows[rowIdx].ErrorKind = ""
			doc.Rows[rowIdx].Hint = ""
			if doc.Rows[rowIdx].Password != "" && doc.Rows[rowIdx].Password == snap.Password {
				doc.Rows[rowIdx].Password = ""
				wiped++
				res.Results[idx].PasswordWiped = true
			}
		} else {
			doc.Rows[rowIdx].LastStatus = "failed"
			doc.Rows[rowIdx].LastError = rr.Error
			doc.Rows[rowIdx].ErrorKind = rr.ErrorKind
			doc.Rows[rowIdx].Hint = rr.Hint
		}
	}
	res.PasswordsWiped = wiped
	if res.Failed == 0 {
		doc.Status = "applied"
	} else if res.Succeeded > 0 {
		doc.Status = "partial"
	} else {
		doc.Status = "pending"
	}
	doc.UpdatedAt = model.Now()
	doc.LastResult = &res

	if opts.DeleteAfter && res.Failed == 0 {
		if p, pErr := s.pathFor(doc.ID); pErr == nil {
			_ = os.Remove(p)
			res.FileDeleted = true
		}
		return toDetail(doc), res, nil
	}

	if err := s.writeLocked(doc); err != nil {
		return toDetail(doc), res, err
	}
	return toDetail(doc), res, nil
}

func findMatchingRowIndex(rows []storedRow, matched []bool, snap storedRow) int {
	if snap.RowID != "" {
		for i, r := range rows {
			if !matched[i] && r.RowID == snap.RowID {
				return i
			}
		}
	}
	for i, r := range rows {
		if !matched[i] && sameTarget(r, snap.Host, snap.Port, snap.Username) {
			return i
		}
	}
	return -1
}

func (s *Store) pathFor(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !safeIDRE.MatchString(id) {
		return "", errors.New("草稿 ID 无效")
	}
	return filepath.Join(s.dir, id+".json"), nil
}

func (s *Store) readLocked(id string) (storedDraft, error) {
	p, err := s.pathFor(id)
	if err != nil {
		return storedDraft{}, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return storedDraft{}, fmt.Errorf("草稿 %s 不存在: %w", id, os.ErrNotExist)
		}
		return storedDraft{}, err
	}
	var doc storedDraft
	if err := json.Unmarshal(raw, &doc); err != nil {
		return storedDraft{}, fmt.Errorf("草稿文件损坏: %w", err)
	}
	return doc, nil
}

func (s *Store) writeLocked(doc storedDraft) error {
	p, err := s.pathFor(doc.ID)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".draft-*.tmp")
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
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = sshkey.ProtectPrivateFile(tmpPath)
	_ = os.Remove(p)
	if err := os.Rename(tmpPath, p); err != nil {
		return err
	}
	cleanup = false
	_ = sshkey.ProtectPrivateFile(p)
	return nil
}

func toSummary(doc storedDraft) model.ImportDraftSummary {
	pwCount := 0
	okCount := 0
	failCount := 0
	for _, r := range doc.Rows {
		if r.Password != "" {
			pwCount++
		}
		switch r.LastStatus {
		case "ok":
			okCount++
		case "failed":
			failCount++
		}
	}
	return model.ImportDraftSummary{
		ID:             doc.ID,
		Title:          doc.Title,
		CreatedAt:      doc.CreatedAt,
		UpdatedAt:      doc.UpdatedAt,
		Status:         doc.Status,
		RowCount:       len(doc.Rows),
		PasswordCount:  pwCount,
		SucceededCount: okCount,
		FailedCount:    failCount,
		DefaultKeyPath: doc.DefaultKeyPath,
	}
}

func toDetail(doc storedDraft) model.ImportDraftDetail {
	rows := make([]model.DraftRowView, 0, len(doc.Rows))
	for _, r := range doc.Rows {
		rows = append(rows, model.DraftRowView{
			RowIndex:    r.RowIndex,
			Name:        r.Name,
			Host:        r.Host,
			Port:        r.Port,
			Username:    r.Username,
			Group:       r.Group,
			KeyPath:     r.KeyPath,
			HasPassword: r.Password != "",
			Notes:       r.Notes,
			Enabled:     r.Enabled,
			LastStatus:  r.LastStatus,
			LastError:   r.LastError,
			ErrorKind:   r.ErrorKind,
			Hint:        r.Hint,
		})
	}
	return model.ImportDraftDetail{
		ImportDraftSummary: toSummary(doc),
		Rows:               rows,
		LastResult:         doc.LastResult,
	}
}
