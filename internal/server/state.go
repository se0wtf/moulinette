// Package server implements the web UI: HTTP server, HTMX handlers,
// SSE log streaming, and config editing.
//
// Design decisions realized here:
//   ADR 0001 — Go single binary, HTMX embedded frontend
//   ADR 0009 — configurable bind address and port
package server

import (
	"sync"
	"time"

	"github.com/se0wtf/moulinette/internal/config"
	syncplan "github.com/se0wtf/moulinette/internal/sync"
	"github.com/se0wtf/moulinette/internal/transcode"
)

// SyncStatus represents the current state of a sync operation.
type SyncStatus int

const (
	StatusIdle SyncStatus = iota
	StatusPlanning
	StatusRunning
	StatusDone
	StatusError
)

func (s SyncStatus) String() string {
	switch s {
	case StatusIdle:
		return "idle"
	case StatusPlanning:
		return "planning"
	case StatusRunning:
		return "running"
	case StatusDone:
		return "done"
	case StatusError:
		return "error"
	default:
		return "unknown"
	}
}

// LogEntry is a single line in the log buffer.
type LogEntry struct {
	Time    time.Time
	Level   string // "info", "warn", "error"
	Message string
}

// TranscodeRecord is a completed or failed transcode.
type TranscodeRecord struct {
	File     string
	DestName string
	Duration time.Duration
	Error    string
	Time     time.Time
}

// State holds the shared application state for the web UI.
// All fields are protected by mu.
type State struct {
	mu sync.RWMutex

	cfg        *config.Config
	configPath string

	// Sync state.
	status      SyncStatus
	statusError string
	currentPlan *syncplan.SyncPlan
	lastResult  *transcode.ExecuteResult
	lastSyncAt  time.Time
	progress    transcode.ProgressInfo

	// Log buffer (ring buffer, max 500 entries).
	logs    []LogEntry
	logChan chan LogEntry

	// Transcode history (ring buffer, max 100 entries).
	history []TranscodeRecord

	// SSE subscribers.
	subscribers map[chan LogEntry]bool
}

// NewState creates a new State with the given config.
func NewState(cfg *config.Config, configPath string) *State {
	return &State{
		cfg:         cfg,
		configPath:  configPath,
		status:      StatusIdle,
		logs:        make([]LogEntry, 0, 500),
		logChan:     make(chan LogEntry, 100),
		history:     make([]TranscodeRecord, 0, 100),
		subscribers: make(map[chan LogEntry]bool),
	}
}

// Config returns the current config.
func (s *State) Config() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// ConfigPath returns the path to the config file.
func (s *State) ConfigPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.configPath
}

// Status returns the current sync status.
func (s *State) Status() (SyncStatus, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status, s.statusError
}

// SetStatus updates the sync status.
func (s *State) SetStatus(status SyncStatus, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
	s.statusError = errMsg
	if status == StatusDone || status == StatusError {
		s.lastSyncAt = time.Now()
	}
}

// CurrentPlan returns the current sync plan (may be nil).
func (s *State) CurrentPlan() *syncplan.SyncPlan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentPlan
}

// SetPlan stores the current plan.
func (s *State) SetPlan(plan *syncplan.SyncPlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentPlan = plan
}

// LastResult returns the last execution result (may be nil).
func (s *State) LastResult() *transcode.ExecuteResult {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastResult
}

// SetResult stores the execution result.
func (s *State) SetResult(result *transcode.ExecuteResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastResult = result
}

// LastSyncAt returns when the last sync completed.
func (s *State) LastSyncAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastSyncAt
}

// Progress returns the current sync progress.
func (s *State) Progress() transcode.ProgressInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.progress
}

// SetProgress updates the current sync progress.
func (s *State) SetProgress(p transcode.ProgressInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress = p
}

// Log adds a log entry and broadcasts to SSE subscribers.
func (s *State) Log(level, message string) {
	entry := LogEntry{
		Time:    time.Now(),
		Level:   level,
		Message: message,
	}

	s.mu.Lock()
	// Ring buffer: keep last 500.
	if len(s.logs) >= 500 {
		s.logs = s.logs[1:]
	}
	s.logs = append(s.logs, entry)

	// Broadcast to subscribers (non-blocking).
	for ch := range s.subscribers {
		select {
		case ch <- entry:
		default:
		}
	}
	s.mu.Unlock()
}

// Logs returns the recent log entries.
func (s *State) Logs() []LogEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

// Subscribe returns a channel that receives new log entries.
// The caller must call Unsubscribe when done.
func (s *State) Subscribe() chan LogEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan LogEntry, 50)
	s.subscribers[ch] = true
	return ch
}

// Unsubscribe removes a subscriber channel.
func (s *State) Unsubscribe(ch chan LogEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subscribers, ch)
	close(ch)
}

// AddHistory adds a transcode record to the history.
func (s *State) AddHistory(record TranscodeRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) >= 100 {
		s.history = s.history[1:]
	}
	s.history = append(s.history, record)
}

// History returns the transcode history (most recent first).
func (s *State) History() []TranscodeRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]TranscodeRecord, len(s.history))
	for i, r := range s.history {
		out[len(s.history)-1-i] = r
	}
	return out
}

// RelaxConfig reloads the config from disk.
func (s *State) RelaxConfig(cfg *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}
