package web

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"monitor-demo/internal/traffic"
)

type fakeTraffic struct {
	snapshot traffic.Snapshot
	set      traffic.Rates
	err      error
}

func (f *fakeTraffic) Snapshot() traffic.Snapshot { return f.snapshot }

func (f *fakeTraffic) SetRates(r traffic.Rates) error {
	if f.err != nil {
		return f.err
	}
	f.set = r
	return nil
}

// newTestHandler serves the real templates and static files.
func newTestHandler(t *testing.T, tr *fakeTraffic, crash func()) http.Handler {
	t.Helper()
	if crash == nil {
		crash = func() { t.Error("unexpected crash") }
	}
	h, err := New(Options{
		Frontend: os.DirFS("../../frontend"), Traffic: tr, Crash: crash, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		App: "monitor-demo", Environment: "demo", AgentSocket: "/tmp/agent.sock", DashboardURL: "http://localhost:3333",
		SDKVersion: "0.3.2", QueueLimit: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var sameOrigin = map[string]string{"Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"}

func sampleTraffic() *fakeTraffic {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	return &fakeTraffic{snapshot: traffic.Snapshot{
		Rates:  traffic.Rates{"INFO": 12, "WARN": 0, "ERROR": 3, "CRITICAL": 1, "PANIC": 0},
		Queued: 2, Dropped: 1,
		Rows: []traffic.Row{{ID: 7, CreatedAt: at, Level: "ERROR", Message: "order 7 failed", Status: traffic.StatusQueued}},
	}}
}

func TestThePageShowsTheRatesAndTheSetup(t *testing.T) {
	rec := do(newTestHandler(t, sampleTraffic(), nil), http.MethodGet, "/", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"INFO (routine logs)", `name="ERROR" value="3"`, `name="CRITICAL" value="1"`, "0 / 200", "/tmp/agent.sock",
		"http://localhost:3333", "Go SDK 0.3.2", "/js/demo.js", "/public/tailwindcss-browser-4.1.18.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("CSP %q", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers %v", rec.Header())
	}
}

func TestStateIsTheSnapshotAsJSON(t *testing.T) {
	rec := do(newTestHandler(t, sampleTraffic(), nil), http.MethodGet, "/api/state", "", nil)
	var got traffic.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || got.Queued != 2 || got.Dropped != 1 || len(got.Rows) != 1 || got.Rows[0].Status != traffic.StatusQueued {
		t.Fatalf("status %d state %+v", rec.Code, got)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the state must not be cached")
	}
}

func TestSetRates(t *testing.T) {
	tr := sampleTraffic()
	h := newTestHandler(t, tr, nil)
	rec := do(h, http.MethodPost, "/api/rates", `{"rates":{"ERROR":30,"CRITICAL":2}}`, sameOrigin)
	if rec.Code != http.StatusOK || tr.set["ERROR"] != 30 || tr.set["CRITICAL"] != 2 {
		t.Fatalf("status %d set %v", rec.Code, tr.set)
	}
	for name, test := range map[string]struct {
		body    string
		headers map[string]string
		want    int
	}{
		"not JSON":      {`{"rates":`, sameOrigin, http.StatusBadRequest},
		"unknown field": {`{"rates":{},"extra":1}`, sameOrigin, http.StatusBadRequest},
		"no rates":      {`{}`, sameOrigin, http.StatusBadRequest},
		"form encoded":  {`rates=1`, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
		"too large":     {`{"rates":{"INFO":1},"pad":"` + strings.Repeat("x", maxRatesBody) + `"}`, sameOrigin, http.StatusBadRequest},
	} {
		if rec := do(h, http.MethodPost, "/api/rates", test.body, test.headers); rec.Code != test.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, test.want)
		}
	}
	tr.err = errors.New("ERROR: rate must be 0 to 600 records per minute")
	rec = do(h, http.MethodPost, "/api/rates", `{"rates":{"ERROR":601}}`, sameOrigin)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "0 to 600") {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

// No login: the cross-origin check is what keeps another site, open in the
// presenter's browser, from changing the rates or crashing the app.
func TestCrossOriginRequestsCannotChangeAnything(t *testing.T) {
	tr := sampleTraffic()
	h := newTestHandler(t, tr, nil)
	crossSite := map[string]string{"Sec-Fetch-Site": "cross-site", "Content-Type": "application/json"}
	for _, target := range []string{"/api/rates", "/api/crash"} {
		if rec := do(h, http.MethodPost, target, `{"rates":{"INFO":600}}`, crossSite); rec.Code != http.StatusForbidden {
			t.Errorf("%s from another site: status %d", target, rec.Code)
		}
	}
	if tr.set != nil {
		t.Fatal("rates changed from another site")
	}
}

func TestCrashAnswersThenCrashes(t *testing.T) {
	crashed := make(chan struct{})
	h := newTestHandler(t, sampleTraffic(), func() { close(crashed) })
	rec := do(h, http.MethodPost, "/api/crash", "", map[string]string{"Sec-Fetch-Site": "same-origin"})
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "app_crash") {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
	select {
	case <-crashed:
	case <-time.After(5 * time.Second):
		t.Fatal("the crash did not run")
	}
}

func TestHealthAnswersCentralsProbe(t *testing.T) {
	h := newTestHandler(t, sampleTraffic(), nil)
	rec := do(h, http.MethodGet, "/health", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestStaticFilesOnly(t *testing.T) {
	h := newTestHandler(t, sampleTraffic(), nil)
	for target, want := range map[string]int{
		"/js/demo.js":        http.StatusOK,
		"/public/app.css":    http.StatusOK,
		"/public/nothing.js": http.StatusNotFound,
		"/public/.hidden":    http.StatusNotFound,
		"/public/":           http.StatusNotFound,
		"/templates/x.html":  http.StatusNotFound,
		"/api/rates":         http.StatusMethodNotAllowed,
		"/elsewhere":         http.StatusNotFound,
	} {
		if rec := do(h, http.MethodGet, target, "", nil); rec.Code != want {
			t.Errorf("GET %s: status %d, want %d", target, rec.Code, want)
		}
	}
	if rec := do(h, http.MethodGet, "/js/demo.js", "", nil); !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("content type %q", rec.Header().Get("Content-Type"))
	}
}
