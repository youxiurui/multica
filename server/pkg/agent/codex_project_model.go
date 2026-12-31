package agent

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only the parent supplies credentials and transport. The project and task
// payload cannot configure the upstream or inherit the parent's environment.
type projectModel struct {
	defaultModel string
	endpoint     string
	key          func() string
	transport    http.RoundTripper
}

var errProjectModel = errors.New("project model unavailable")

const (
	officialResponses  = "https://api.openai.com/v1/responses"
	globalRelayKeyVar  = "SUB2API_API_KEY"
	proxyConfigVar     = "MULTICA_PROJECT_CODEX_CONFIG"
	proxyURLVar        = "MULTICA_PROJECT_RESPONSES_URL"
	proxyKeyVar        = "MULTICA_PROJECT_RESPONSES_KEY"
	proxyCredentialVar = "MULTICA_PROJECT_RESPONSES_CREDENTIAL"
)

func projectTransport() http.RoundTripper {
	// No proxy from the environment or automatic redirect handling.
	return &http.Transport{ResponseHeaderTimeout: 2 * time.Minute, DisableKeepAlives: true}
}

// TakeProjectResponsesProxy runs once at daemon startup, before launching
// children. Never consult agent settings, task variables or Codex profiles.
// Keep the nonsecret routing and credential selectors across daemon handoff.
func TakeProjectResponsesProxy() (*ProjectModel, error) {
	return takeProjectResponsesProxy(globalResponsesEndpoint, "/")
}

func takeProjectResponsesProxy(resolve func(string) (string, error), root string) (*ProjectModel, error) {
	config, hasConfig := os.LookupEnv(proxyConfigVar)
	endpoint, hasURL := os.LookupEnv(proxyURLVar)
	key, hasKey := os.LookupEnv(proxyKeyVar)
	source, managed := os.LookupEnv(proxyCredentialVar)
	var model string
	automatic := !hasURL && !hasKey && !hasConfig && !managed
	if automatic {
		var err error
		endpoint, model, err = defaultProjectProvider(root)
		if err != nil || endpoint == "" {
			return nil, err
		}
	}
	if err := os.Unsetenv(proxyKeyVar); err != nil {
		return nil, errProjectModel
	}
	if managed && (source != "systemd" || hasKey) {
		return nil, errProjectModel
	}
	if hasConfig {
		if hasURL || config == "" {
			return nil, errProjectModel
		}
		var err error
		endpoint, err = resolve(config)
		if err != nil {
			return nil, errProjectModel
		}
	}
	address, path, ok := strings.Cut(strings.TrimPrefix(endpoint, "http://"), "/")
	ap, err := netip.ParseAddrPort(address)
	if !ok || err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.1") || ap.Port() == 0 ||
		(path != "v1/responses" && path != "responses") || endpoint != "http://"+ap.String()+"/"+path {
		return nil, errProjectModel
	}
	if automatic {
		key = os.Getenv(globalRelayKeyVar)
	} else if managed {
		key, err = systemdResponsesKey(root)
		if err != nil {
			return nil, errProjectModel
		}
	}
	if !validProjectKey(key) || key == os.Getenv("OPENAI_API_KEY") {
		return nil, errProjectModel
	}
	return &projectModel{defaultModel: model, endpoint: endpoint, key: func() string { return key }, transport: projectTransport()}, nil
}

func (m *projectModel) available() bool {
	if m == nil {
		return validProjectKey(os.Getenv("OPENAI_API_KEY"))
	}
	return m.key != nil && m.transport != nil && validProjectKey(m.key())
}

func (s *codexProjectSession) connectModel(ctx context.Context, cmd *exec.Cmd) error {
	m := s.model
	if ctx.Err() != nil || !m.available() {
		return errProjectModel
	}
	if m == nil {
		m = &projectModel{key: func() string { return os.Getenv("OPENAI_API_KEY") }, transport: projectTransport()}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return errProjectModel
	}
	host, token := ln.Addr().String(), rand.Text()
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0), Handler: m.handler(ctx, host, token)}
	context.AfterFunc(ctx, func() { srv.Close() })
	go srv.Serve(ln)
	cmd.Env = append(cmd.Env, "MULTICA_MODEL_SESSION="+token)
	cmd.Args = append(cmd.Args, "-c", `model_provider="multica"`, "-c", fmt.Sprintf(`model_providers.multica={name="Multica",base_url="http://%s",wire_api="responses",env_key="MULTICA_MODEL_SESSION"}`, host), "-c", `shell_environment_policy.exclude=["MULTICA_MODEL_SESSION"]`)
	return nil
}

func (m *projectModel) handler(ctx context.Context, host, token string) http.Handler {
	boundKey := m.key()
	endpoint := m.endpoint
	if endpoint == "" {
		endpoint = officialResponses
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil || r.Host != host || r.Method != "POST" || r.RequestURI != "/responses" || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		key := m.key()
		if !validProjectKey(key) || key != boundKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		requestCtx, cancel := context.WithCancel(r.Context())
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		req, err := http.NewRequestWithContext(requestCtx, "POST", endpoint, r.Body)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+key)
		// RoundTrip never follows redirects. Never expose upstream errors or headers.
		res, err := m.transport.RoundTrip(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if res.StatusCode != 200 || media != "text/event-stream" {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", media)
		w.Header().Set("Cache-Control", "no-store")
		buf := make([]byte, 32768)
		for {
			n, e := res.Body.Read(buf)
			if n > 0 {
				if _, err = w.Write(buf[:n]); err != nil {
					return
				}
				if http.NewResponseController(w).Flush() != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	})
}

func validProjectKey(key string) bool {
	return key != "" && strings.IndexFunc(key, func(r rune) bool { return r < 0x21 || r > 0x7e }) == -1
}
