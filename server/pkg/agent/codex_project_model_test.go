package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

type projectRoundTrip func(*http.Request) (*http.Response, error)

func (f projectRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProjectModelBoundary(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	key := "fixture-upstream"
	calls := 0
	status := 200
	m := &projectModel{key: func() string { return key }, transport: projectRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.openai.com/v1/responses" || r.Header.Get("Authorization") != "Bearer fixture-upstream" || r.Header.Get("Cookie") != "" {
			t.Fatal("incorrect upstream")
		}
		h := http.Header{"Content-Type": {"text/event-stream"}, "Location": {"https://invalid.example"}, "X-Test": {key}}
		body := "data: ok\n\n"
		if status != 200 {
			body = key
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	h := m.handler(ctx, "localhost", "local")
	check := func(method, path, host, token string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Cookie", "untrusted")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Location") != "" || w.Header().Get("X-Test") != "" || strings.Contains(w.Body.String(), "fixture-upstream") {
			t.Fatalf("response %d", w.Code)
		}
	}
	check("POST", "/responses", "localhost", "local", 200)
	check("POST", "/responses", "other", "local", 403)
	check("POST", "/responses", "localhost", "previous", 403)
	check("GET", "/responses", "localhost", "local", 403)
	for _, path := range []string{"/other", "/responses?target=other", "http://other/responses", "/%72esponses"} {
		check("POST", path, "localhost", "local", 403)
	}
	for _, status = range []int{307, 401} {
		check("POST", "/responses", "localhost", "local", 502)
	}
	key = "rotated"
	check("POST", "/responses", "localhost", "local", 401)
	key = ""
	check("POST", "/responses", "localhost", "local", 401)
	cancel()
	check("POST", "/responses", "localhost", "local", 403)
	if calls != 3 {
		t.Fatal(calls)
	}
}

func TestProjectModelParentOnly(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	s := &codexProjectSession{}
	cmd := &exec.Cmd{}
	if s.connectModel(t.Context(), cmd) == nil {
		t.Fatal("missing credentials")
	}
	t.Setenv("OPENAI_API_KEY", "synthetic-secret")
	if err := s.connectModel(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(append(cmd.Args, cmd.Env...), " "), "synthetic-secret") {
		t.Fatal("upstream key exposed")
	}
}

func TestProjectProxyConfiguration(t *testing.T) {
	t.Setenv(proxyCredentialVar, "")
	os.Unsetenv(proxyCredentialVar)
	t.Setenv(proxyConfigVar, "")
	os.Unsetenv(proxyConfigVar)
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:9999")
	t.Setenv(proxyURLVar, "")
	t.Setenv(proxyKeyVar, "")
	os.Unsetenv(proxyURLVar)
	os.Unsetenv(proxyKeyVar)
	if m, err := takeProjectResponsesProxy(globalResponsesEndpoint, t.TempDir()); m != nil || err != nil {
		t.Fatal("ambient settings selected a proxy")
	}
	for _, url := range []string{"", "http://localhost:80/responses", "http://127.0.0.1/responses", "https://127.0.0.1:443/v1/responses", "http://127.0.0.1:0/responses", "http://127.0.0.1:65536/responses", "http://127.0.0.1:8080@other/responses", "http://127.0.0.1:80/responses?", "http://127.0.0.1:80/responses#", "http://127.0.0.1:80/%72esponses", "http://127.0.0.1:80/other", "http://192.0.2.1:80/v1/responses"} {
		t.Setenv(proxyURLVar, url)
		t.Setenv(proxyKeyVar, "proxy-fixture")
		if m, err := TakeProjectResponsesProxy(); err == nil || m != nil {
			t.Fatal("invalid destination accepted")
		}
	}
	t.Setenv(proxyURLVar, "http://127.0.0.1:1234/responses")
	for _, key := range []string{"", "official-fixture", "bad\rkey", "with space"} {
		t.Setenv(proxyKeyVar, key)
		if m, err := TakeProjectResponsesProxy(); err == nil || m != nil {
			t.Fatal("invalid credential accepted")
		}
	}
	if _, err := TakeProjectResponsesProxy(); err == nil {
		t.Fatal("handoff fell back to official credentials")
	}
}

func TestProjectProxyForwarding(t *testing.T) {
	t.Setenv(proxyCredentialVar, "")
	os.Unsetenv(proxyCredentialVar)
	t.Setenv(proxyConfigVar, "")
	os.Unsetenv(proxyConfigVar)
	var redirects atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects.Add(1) }))
	defer other.Close()
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/responses" || r.Header.Get("Authorization") != "Bearer proxy-fixture" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Forwarded-Host") != "" {
			t.Error("unexpected upstream request")
		}
		w.Header().Set("X-Private", "proxy-fixture")
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			io.WriteString(w, "data: one\n\n")
			w.(http.Flusher).Flush()
			io.WriteString(w, "data: two\n\n")
		case 2:
			http.Redirect(w, r, other.URL, 307)
		case 3:
			http.Error(w, "proxy-fixture", 401)
		default:
			io.WriteString(w, "proxy-fixture")
		}
	}))
	defer target.Close()
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	t.Setenv(proxyURLVar, target.URL+"/responses")
	t.Setenv(proxyKeyVar, "proxy-fixture")
	m, err := TakeProjectResponsesProxy()
	if err != nil || m == nil {
		t.Fatal("proxy not configured")
	}
	if _, ok := os.LookupEnv(proxyKeyVar); ok {
		t.Fatal("parent credential still inherited")
	}
	t.Setenv(proxyURLVar, other.URL+"/responses")
	cmd := &exec.Cmd{}
	if err := (&codexProjectSession{model: m}).connectModel(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	launch := strings.Join(append(cmd.Args, cmd.Env...), " ")
	if strings.Contains(launch, "-fixture") || strings.Contains(launch, target.URL) {
		t.Fatal("parent authentication exposed to CLI")
	}
	h := m.handler(t.Context(), "session", "local")
	for i, want := range []int{200, 502, 502, 502} {
		r := httptest.NewRequest("POST", "/responses", strings.NewReader("{}"))
		r.Host = "session"
		r.Header.Set("Authorization", "Bearer local")
		r.Header.Set("X-Forwarded-Host", other.URL)
		r.Header.Set("Cookie", "private")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Location") != "" || w.Header().Get("X-Private") != "" || strings.Contains(w.Body.String(), "fixture") {
			t.Fatalf("request %d, status %d", i, w.Code)
		}
		if i == 0 && (!w.Flushed || w.Body.String() != "data: one\n\ndata: two\n\n") {
			t.Fatal("bad SSE stream")
		}
	}
	if redirects.Load() != 0 || calls.Load() != 4 {
		t.Fatal("unexpected destination")
	}
}

func TestProjectProxyDisabledOnInvalidHandoff(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	if _, _, err := NewMountedProject(t.Context(), Config{}, nil); err != errProjectModel {
		t.Fatal("missing official credential did not stop launch")
	}
	t.Setenv("OPENAI_API_KEY", "synthetic-official")
	if _, _, err := NewMountedProject(t.Context(), Config{}, &ProjectModel{}); err != errProjectModel {
		t.Fatal("disabled proxy did not stop launch")
	}
}
