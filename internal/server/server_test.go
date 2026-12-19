package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/se0wtf/moulinette/internal/config"
)

func testConfig(t *testing.T) (*config.Config, string) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "moulinette.yaml")

	content := `
source:
  path: "/source"
settings:
  web_bind: "127.0.0.1"
  web_port: 8080
destination_libraries:
  - name: "immich"
    path: "/dest/immich"
    type: "normal"
    container: "mp4"
default:
  keep_framerate: true
  keep_aspect_ratio: true
  keep_timecode: true
  container: "mp4"
  transcode:
    codec: "hevc"
    resolution: "1080p"
    crf: 23
    audio: "copy"
  destinations:
    - "immich"
rules: []
`
	os.WriteFile(configPath, []byte(content), 0o644)

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg, configPath
}

func TestState_LogBuffer(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)

	// Add more than 500 entries to test ring buffer.
	for i := 0; i < 600; i++ {
		state.Log("info", "test message")
	}

	logs := state.Logs()
	if len(logs) != 500 {
		t.Errorf("expected 500 logs (ring buffer), got %d", len(logs))
	}
}

func TestState_Subscribe(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)

	ch := state.Subscribe()
	defer state.Unsubscribe(ch)

	state.Log("info", "hello")

	select {
	case entry := <-ch:
		if entry.Message != "hello" {
			t.Errorf("expected 'hello', got %q", entry.Message)
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("timed out waiting for log entry")
	}
}

func TestState_History(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)

	state.AddHistory(TranscodeRecord{File: "a.mp4", DestName: "immich", Duration: time.Second})
	state.AddHistory(TranscodeRecord{File: "b.mp4", DestName: "immich", Duration: 2 * time.Second})

	history := state.History()
	if len(history) != 2 {
		t.Fatalf("expected 2 history entries, got %d", len(history))
	}
	// Most recent first.
	if history[0].File != "b.mp4" {
		t.Errorf("expected most recent first, got %s", history[0].File)
	}
}

func TestServer_Dashboard(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Moulinette") {
		t.Error("expected 'Moulinette' in response")
	}
	if !strings.Contains(body, "htmx") {
		t.Error("expected htmx script in response")
	}
}

func TestServer_StatusEndpoint(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	req := httptest.NewRequest("GET", "/status", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "idle") {
		t.Error("expected 'idle' status in response")
	}
}

func TestServer_DestinationsEndpoint(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	req := httptest.NewRequest("GET", "/destinations", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "immich") {
		t.Error("expected 'immich' in response")
	}
}

func TestServer_ConfigGet(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	req := httptest.NewRequest("GET", "/config", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "source:") {
		t.Error("expected YAML content in response")
	}
}

func TestServer_ConfigPost_Valid(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Read current config and modify it slightly.
	current, _ := os.ReadFile(configPath)
	newContent := strings.Replace(string(current), "crf: 23", "crf: 25", 1)

	form := "yaml=" + strings.ReplaceAll(newContent, "\n", "%0A")
	form = strings.ReplaceAll(form, ":", "%3A")
	form = strings.ReplaceAll(form, " ", "+")

	req := httptest.NewRequest("POST", "/config", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "success") {
		t.Errorf("expected success message, got: %s", rec.Body.String())
	}
}

func TestServer_ConfigPost_Invalid(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	// Invalid YAML.
	form := "yaml=" + strings.ReplaceAll("invalid: [yaml: content", " ", "+")
	req := httptest.NewRequest("POST", "/config", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "error") && !strings.Contains(body, "parse") && !strings.Contains(body, "validation") {
		t.Errorf("expected error message, got: %s", body)
	}
}

func TestServer_ConfigPost_Empty(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	form := "yaml="
	req := httptest.NewRequest("POST", "/config", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, "empty") {
		t.Errorf("expected 'empty' error, got: %s", body)
	}
}

func TestServer_HistoryEndpoint(t *testing.T) {
	cfg, configPath := testConfig(t)
	state := NewState(cfg, configPath)
	state.AddHistory(TranscodeRecord{
		File:     "test.mp4",
		DestName: "immich",
		Duration: 5 * time.Second,
		Time:     time.Now(),
	})

	srv, err := NewServer(state, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	req := httptest.NewRequest("GET", "/history", nil)
	rec := httptest.NewRecorder()
	srv.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "test.mp4") {
		t.Error("expected 'test.mp4' in history")
	}
}

func TestSyncStatus_String(t *testing.T) {
	tests := []struct {
		status   SyncStatus
		expected string
	}{
		{StatusIdle, "idle"},
		{StatusPlanning, "planning"},
		{StatusRunning, "running"},
		{StatusDone, "done"},
		{StatusError, "error"},
	}
	for _, tt := range tests {
		if tt.status.String() != tt.expected {
			t.Errorf("SyncStatus(%d).String() = %q, want %q", tt.status, tt.status.String(), tt.expected)
		}
	}
}

func TestHtmlEscape(t *testing.T) {
	input := `<script>alert("xss")</script>`
	output := htmlEscape(input)
	if strings.Contains(output, "<script>") {
		t.Error("HTML not escaped")
	}
	if !strings.Contains(output, "&lt;script&gt;") {
		t.Error("expected escaped HTML entities")
	}
}
