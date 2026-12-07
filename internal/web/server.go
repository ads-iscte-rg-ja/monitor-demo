// Package web serves the demo's page: the rates, the SDK's queue and the
// latest records, plus /health for central's probe. There is no login: run it
// on a machine you control.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"

	"monitor-demo/internal/traffic"
)

// contentSecurityPolicy is central's (ADR-0016): scripts only from this origin
// and no inline scripts; styles allow 'unsafe-inline' because the Tailwind
// browser build writes the generated CSS into a <style> element.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; " +
	"frame-ancestors 'none'"

const maxRatesBody = 4 << 10

// Traffic is the generator as the page needs it.
type Traffic interface {
	Snapshot() traffic.Snapshot
	SetRates(traffic.Rates) error
}

// Options configure the page.
type Options struct {
	// Frontend holds partials/, templates/, public/ and js/.
	Frontend fs.FS
	Traffic  Traffic
	// Crash ends the process with an unrecovered panic; it runs in its own goroutine.
	Crash  func()
	Logger *slog.Logger
	// Shown on the page.
	App, Environment, AgentSocket, DashboardURL, SDKVersion string
	QueueLimit                                              int
}

type server struct {
	Options
	page *template.Template
}

// New returns the demo's handler.
func New(o Options) (http.Handler, error) {
	page, err := template.ParseFS(o.Frontend, "partials/*.html", "templates/index.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	if page.Lookup("base") == nil || page.Lookup("main") == nil {
		return nil, errors.New("templates must define base and main")
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	s := &server{Options: o, page: page}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/rates", s.setRates)
	mux.HandleFunc("POST /api/crash", s.crash)
	mux.HandleFunc("GET /health", health)
	mux.HandleFunc("GET /public/{file}", s.static("public"))
	mux.HandleFunc("GET /js/{file}", s.static("js"))
	// No login, so no session to ride: the cross-origin check still keeps other
	// sites from changing the rates or crashing the app from a visitor's browser.
	return securityHeaders(http.NewCrossOriginProtection().Handler(mux)), nil
}

type levelField struct {
	Name, Label, Hint string
	Rate, Max         int
}

func (s *server) index(w http.ResponseWriter, _ *http.Request) {
	snapshot := s.Traffic.Snapshot()
	levels := make([]levelField, 0, len(monitorsdk.Levels))
	for _, level := range monitorsdk.Levels {
		field := levelField{Name: level, Label: level, Hint: "errors", Rate: snapshot.Rates[level], Max: traffic.MaxRate}
		if level == monitorsdk.LevelInfo {
			field.Label, field.Hint = "INFO (routine logs)", "logs"
		}
		levels = append(levels, field)
	}
	var page bytes.Buffer
	if err := s.page.ExecuteTemplate(&page, "base", map[string]any{
		"App": s.App, "Environment": s.Environment, "AgentSocket": s.AgentSocket, "DashboardURL": s.DashboardURL,
		"SDKVersion": s.SDKVersion, "QueueLimit": s.QueueLimit, "Levels": levels,
	}); err != nil {
		s.Logger.Error("render the page", "error", err)
		http.Error(w, "Page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = page.WriteTo(w)
}

func (s *server) state(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Traffic.Snapshot())
}

func (s *server) setRates(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "send the rates as JSON"})
		return
	}
	var body struct {
		Rates traffic.Rates `json:"rates"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRatesBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.Rates == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected {\"rates\": {\"LEVEL\": per minute, ...}}"})
		return
	}
	if err := s.Traffic.SetRates(body.Rates); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.Logger.Info("rates changed from the page", "rates", body.Rates)
	writeJSON(w, http.StatusOK, s.Traffic.Snapshot())
}

func (s *server) crash(w http.ResponseWriter, _ *http.Request) {
	s.Logger.Warn("crash requested from the page")
	writeJSON(w, http.StatusAccepted, map[string]string{
		"message": "Crashing now: the remote will report a PANIC app_crash to central.",
	})
	// net/http recovers a panic in a handler; one in another goroutine ends
	// the process, as a real crash does.
	go s.Crash()
}

// health answers central's probe (a 2xx means available).
func health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// static serves one file of dir: no listings, subfolders or hidden files.
func (s *server) static(dir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
			http.NotFound(w, r)
			return
		}
		path := dir + "/" + name
		if info, err := fs.Stat(s.Frontend, path); err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		// G703: an fs.FS path cannot leave its root (fs.ValidPath refuses ".."),
		// and name is a single segment without a leading dot, checked above.
		http.ServeFileFS(w, r, s.Frontend, path) //nolint:gosec // see G703 note above
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
