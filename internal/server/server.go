package server

import (
	"fmt"
	"html/template"
	"net/http"
	"os"

	"github.com/se0wtf/moulinette/internal/config"
)

// Server is the HTTP server for the web UI.
type Server struct {
	state    *State
	mux      *http.ServeMux
	templates *template.Template
	bind     string
	port     int
}

// NewServer creates a new HTTP server.
func NewServer(state *State, bind string, port int) (*Server, error) {
	// Load templates from embedded filesystem.
	tmpl, err := loadTemplates()
	if err != nil {
		return nil, fmt.Errorf("load templates: %w", err)
	}

	s := &Server{
		state:     state,
		mux:       http.NewServeMux(),
		templates: tmpl,
		bind:      bind,
		port:      port,
	}

	s.routes()
	return s, nil
}

// routes registers all HTTP handlers.
func (s *Server) routes() {
	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("POST /sync", s.handleSync)
	s.mux.HandleFunc("POST /dry-run", s.handleDryRun)
	s.mux.HandleFunc("GET /status", s.handleStatus)
	s.mux.HandleFunc("GET /plan", s.handlePlan)
	s.mux.HandleFunc("GET /logs", s.handleLogs)
	s.mux.HandleFunc("GET /logs/stream", s.handleLogStream)
	s.mux.HandleFunc("GET /history", s.handleHistory)
	s.mux.HandleFunc("GET /config", s.handleConfigGet)
	s.mux.HandleFunc("POST /config", s.handleConfigPost)
	s.mux.HandleFunc("GET /destinations", s.handleDestinations)
}

// Start begins listening for HTTP requests.
func (s *Server) Start() error {
	addr := fmt.Sprintf("%s:%d", s.bind, s.port)
	s.state.Log("info", fmt.Sprintf("web UI listening on http://%s", addr))
	return http.ListenAndServe(addr, s.mux)
}

// loadTemplates parses the embedded HTML templates.
func loadTemplates() (*template.Template, error) {
	return template.ParseFS(templateFS, "templates/*.html")
}

// renderTemplate executes a template and writes to the response.
func (s *Server) renderTemplate(w http.ResponseWriter, name string, data interface{}) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, name, data); err != nil {
		http.Error(w, fmt.Sprintf("template error: %v", err), http.StatusInternalServerError)
	}
}

// configYAML reads the raw YAML config file.
func (s *Server) configYAML() (string, error) {
	data, err := os.ReadFile(s.state.ConfigPath())
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// reloadConfig reads and validates the config from disk.
func (s *Server) reloadConfig() (*config.Config, error) {
	cfg, err := config.Load(s.state.ConfigPath())
	if err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}
