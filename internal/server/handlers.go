package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/se0wtf/moulinette/internal/config"
	"github.com/se0wtf/moulinette/internal/metadata"
	syncplan "github.com/se0wtf/moulinette/internal/sync"
	"github.com/se0wtf/moulinette/internal/transcode"
)

// DashboardData is the view model for the main dashboard.
type DashboardData struct {
	Status      SyncStatus
	StatusError string
	LastSyncAt  time.Time
	LastResult  *transcode.ExecuteResult
	Logs        []LogEntry
	History     []TranscodeRecord
	ConfigYAML  string
	Destinations []DestInfo
	Plan        *syncplan.SyncPlan
	Progress    transcode.ProgressInfo
}

// DestInfo is the view model for a destination.
type DestInfo struct {
	Name   string
	Type   string
	Path   string
	Status string // "online" or "offline"
	Reason string // populated when offline
}

// handleDashboard renders the main page.
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	status, errMsg := s.state.Status()
	yaml, _ := s.configYAML()

	data := DashboardData{
		Status:      status,
		StatusError: errMsg,
		LastSyncAt:  s.state.LastSyncAt(),
		LastResult:  s.state.LastResult(),
		Logs:        s.state.Logs(),
		History:     s.state.History(),
		ConfigYAML:  yaml,
		Destinations: s.getDestInfos(),
		Plan:        s.state.CurrentPlan(),
		Progress:    s.state.Progress(),
	}

	s.renderTemplate(w, "layout", data)
}

// handleStatus returns the status partial for HTMX polling.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	status, errMsg := s.state.Status()
	data := DashboardData{
		Status:      status,
		StatusError: errMsg,
		LastSyncAt:  s.state.LastSyncAt(),
		LastResult:  s.state.LastResult(),
		Progress:    s.state.Progress(),
	}
	s.renderTemplate(w, "status", data)
}

// handleDestinations returns the destinations partial.
func (s *Server) handleDestinations(w http.ResponseWriter, r *http.Request) {
	data := DashboardData{
		Destinations: s.getDestInfos(),
	}
	s.renderTemplate(w, "destinations", data)
}

// handleHistory returns the history partial.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	data := DashboardData{
		History: s.state.History(),
	}
	s.renderTemplate(w, "history", data)
}

// handlePlan returns the current plan partial.
func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	data := DashboardData{
		Plan: s.state.CurrentPlan(),
	}
	s.renderTemplate(w, "plan", data)
}

// handleLogs returns recent log entries as HTML.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	data := DashboardData{
		Logs: s.state.Logs(),
	}
	s.renderTemplate(w, "layout", data)
}

// handleDryRun builds a plan synchronously and returns the plan partial.
func (s *Server) handleDryRun(w http.ResponseWriter, r *http.Request) {
	status, _ := s.state.Status()
	if status == StatusPlanning || status == StatusRunning {
		http.Error(w, "sync already in progress", http.StatusConflict)
		return
	}

	s.state.SetStatus(StatusPlanning, "")
	s.state.Log("info", "dry-run: building plan...")

	cfg := s.state.Config()
	exiftool := metadata.NewExifTool("")
	planner := syncplan.NewPlanner(cfg, exiftool)

	plan, err := planner.BuildPlan()
	if err != nil {
		s.state.Log("error", fmt.Sprintf("dry-run failed: %v", err))
		s.state.SetStatus(StatusError, err.Error())
		data := DashboardData{Plan: nil}
		s.renderTemplate(w, "plan", data)
		return
	}

	s.state.SetPlan(plan)
	s.state.SetStatus(StatusIdle, "")
	s.state.Log("info", fmt.Sprintf("dry-run: %d transcodes, %d deletes, %d errors",
		plan.TranscodeCount(), len(plan.Deletes), plan.ErrorCount()))

	data := DashboardData{Plan: plan}
	s.renderTemplate(w, "plan", data)
}

// handleSync triggers a full sync execution in the background.
func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	status, _ := s.state.Status()
	if status == StatusPlanning || status == StatusRunning {
		http.Error(w, "sync already in progress", http.StatusConflict)
		return
	}

	s.state.SetStatus(StatusPlanning, "")
	s.state.Log("info", "sync: starting...")

	go s.runSync()

	// Return updated status.
	data := DashboardData{
		Status:      StatusPlanning,
		LastSyncAt:  s.state.LastSyncAt(),
		LastResult:  s.state.LastResult(),
	}
	s.renderTemplate(w, "status", data)
}

// runSync executes the full sync pipeline in a goroutine.
func (s *Server) runSync() {
	cfg := s.state.Config()

	// Check exiftool.
	exiftool := metadata.NewExifTool("")
	if err := exiftool.CheckVersion(); err != nil {
		s.state.Log("error", fmt.Sprintf("exiftool: %v", err))
		s.state.SetStatus(StatusError, err.Error())
		return
	}

	// Build plan.
	s.state.SetStatus(StatusPlanning, "")
	planner := syncplan.NewPlanner(cfg, exiftool)
	plan, err := planner.BuildPlan()
	if err != nil {
		s.state.Log("error", fmt.Sprintf("plan: %v", err))
		s.state.SetStatus(StatusError, err.Error())
		return
	}
	s.state.SetPlan(plan)
	s.state.Log("info", fmt.Sprintf("plan: %d transcodes, %d deletes",
		plan.TranscodeCount(), len(plan.Deletes)))

	for _, w := range plan.Warnings {
		s.state.Log("warn", w)
	}

	// Check mass delete.
	if plan.MassDeleteRequired {
		s.state.Log("error", fmt.Sprintf("mass delete blocked: %d files exceed threshold", plan.DeleteCount))
		s.state.SetStatus(StatusError, "mass delete requires confirmation")
		return
	}

	// Execute.
	s.state.SetStatus(StatusRunning, "")
	executor := transcode.NewExecutor(cfg)

	executor.OnProgress = func(p transcode.ProgressInfo) {
		s.state.SetProgress(p)
	}

	executor.OnTranscodeStart = func(file string) {
		s.state.Log("info", fmt.Sprintf("transcode started: %s", file))
	}
	executor.OnTranscodeDone = func(file string, duration time.Duration, err error) {
		destName := ""
		for _, fp := range plan.FilePlans {
			if fp.SourceRel == file {
				destName = fp.DestName
				break
			}
		}
		record := TranscodeRecord{
			File:     file,
			DestName: destName,
			Duration: duration,
			Time:     time.Now(),
		}
		if err != nil {
			record.Error = err.Error()
			s.state.Log("error", fmt.Sprintf("transcode failed: %s: %v", file, err))
		} else {
			s.state.Log("info", fmt.Sprintf("transcode done: %s (%s)", file, duration.Round(time.Millisecond)))
		}
		s.state.AddHistory(record)
	}
	executor.OnDelete = func(path string) {
		s.state.Log("info", fmt.Sprintf("deleted: %s", path))
	}
	executor.OnCopy = func(src, dst string) {
		s.state.Log("info", fmt.Sprintf("copied: %s → %s", filepath.Base(src), filepath.Dir(dst)))
	}
	executor.OnLog = func(msg string) {
		s.state.Log("info", msg)
	}

	// Clean up stale temp files.
	for _, dest := range cfg.Destinations {
		destPath := cfg.ResolvePath(dest.Path)
		executor.CleanupTempFiles(destPath)
	}

	result, err := executor.Execute(plan, false)
	s.state.SetResult(result)

	if err != nil {
		s.state.Log("error", fmt.Sprintf("sync failed: %v", err))
		s.state.SetStatus(StatusError, err.Error())
		return
	}

	s.state.Log("info", fmt.Sprintf("sync complete: %d transcoded, %d copied, %d failed, %d deleted",
		result.Transcoded, result.Copied, result.Failed, result.Deleted))
	s.state.SetStatus(StatusDone, "")
}

// handleLogStream is the SSE endpoint for live log streaming.
func (s *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	ch := s.state.Subscribe()
	defer s.state.Unsubscribe(ch)

	// Send existing logs first.
	for _, entry := range s.state.Logs() {
		fmt.Fprintf(w, "data: %s\n\n", formatLogEntry(entry))
	}
	flusher.Flush()

	// Stream new entries.
	for {
		select {
		case <-r.Context().Done():
			return
		case entry := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", formatLogEntry(entry))
			flusher.Flush()
		}
	}
}

// handleConfigGet returns the current config YAML.
func (s *Server) handleConfigGet(w http.ResponseWriter, r *http.Request) {
	yaml, err := s.configYAML()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(yaml))
}

// handleConfigPost validates and saves a new config.
func (s *Server) handleConfigPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "parse form", http.StatusBadRequest)
		return
	}

	yamlContent := r.FormValue("yaml")
	if strings.TrimSpace(yamlContent) == "" {
		s.renderTemplate(w, "config-result", struct{ Error string }{"config is empty"})
		return
	}

	// Write to temp file and validate.
	tmpPath := s.state.ConfigPath() + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(yamlContent), 0o644); err != nil {
		s.renderTemplate(w, "config-result", struct{ Error string }{fmt.Sprintf("write temp: %v", err)})
		return
	}

	cfg, err := config.Load(tmpPath)
	if err != nil {
		os.Remove(tmpPath)
		s.renderTemplate(w, "config-result", struct{ Error string }{fmt.Sprintf("parse: %v", err)})
		return
	}

	if err := cfg.Validate(); err != nil {
		os.Remove(tmpPath)
		s.renderTemplate(w, "config-result", struct{ Error string }{fmt.Sprintf("validation:\n%v", err)})
		return
	}

	// Valid — atomically replace the config file.
	if err := os.Rename(tmpPath, s.state.ConfigPath()); err != nil {
		os.Remove(tmpPath)
		s.renderTemplate(w, "config-result", struct{ Error string }{fmt.Sprintf("save: %v", err)})
		return
	}

	// Reload into state.
	s.state.RelaxConfig(cfg)
	s.state.Log("info", "config saved and reloaded")

	s.renderTemplate(w, "config-result", struct{ Error string }{})
}

// getDestInfos builds destination info for the template.
// Checks live status on each call — does not rely on cached plan data.
func (s *Server) getDestInfos() []DestInfo {
	cfg := s.state.Config()
	mounts := syncplan.NewMountChecker()

	infos := make([]DestInfo, 0, len(cfg.Destinations))
	for _, d := range cfg.Destinations {
		resolvedPath := cfg.ResolvePath(d.Path)
		status := mounts.CheckDestination(d, resolvedPath)

		info := DestInfo{
			Name: d.Name,
			Type: d.Type,
			Path: d.Path,
		}
		if status.Online {
			info.Status = "online"
		} else {
			info.Status = "offline"
			info.Reason = status.Reason
		}
		infos = append(infos, info)
	}
	return infos
}

// formatLogEntry formats a log entry as an HTML div for SSE.
func formatLogEntry(entry LogEntry) string {
	return fmt.Sprintf(`<div class="log-entry %s"><span class="log-time">%s</span>%s</div>`,
		entry.Level,
		entry.Time.Format("15:04:05"),
		htmlEscape(entry.Message),
	)
}

// htmlEscape escapes HTML special characters.
func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}
