package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Keep the simulated global config tree independent of the runner's home.
func syntheticProvider(t *testing.T, base string) (func(string) (string, error), string) {
	t.Helper()
	t.Setenv(proxyCredentialVar, "")
	os.Unsetenv(proxyCredentialVar)
	root := t.TempDir()
	path := filepath.Join(root, systemProviderConfig)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`model_provider="selected"
[model_providers.other]
base_url="https://invalid.example"
wire_api="responses"
[model_providers.selected]
base_url=%q
wire_api="responses"
env_key="UNRELATED_TEST_VARIABLE"
`, base)
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UNRELATED_TEST_VARIABLE", "unrelated-fixture")
	t.Setenv(proxyConfigVar, systemProviderConfig)
	t.Setenv(proxyURLVar, "")
	os.Unsetenv(proxyURLVar)
	return func(name string) (string, error) {
		if name != systemProviderConfig {
			return "", errProjectModel
		}
		return readGlobalProvider(root, name, os.Geteuid())
	}, path
}

func TestGlobalResponsesAccountDefault(t *testing.T) {
	root := t.TempDir()
	accountPath, err := accountProviderPath()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, accountPath)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{proxyConfigVar, proxyURLVar, proxyKeyVar, proxyCredentialVar} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	t.Setenv(globalRelayKeyVar, "relay-fixture")
	t.Setenv("UNRELATED_TEST_VARIABLE", "unrelated-fixture")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	load := func() (*ProjectModel, error) {
		return takeProjectResponsesProxy(globalResponsesEndpoint, root)
	}
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		if m, err := load(); m != nil || err != errProjectModel {
			t.Fatal("invalid default silently selected a model")
		}
	}
	if m, err := load(); m != nil || err != nil {
		t.Fatal("missing global config blocked official routing")
	}
	write(`model_provider="openai"`)
	if m, err := load(); m != nil || err != nil {
		t.Fatal("built-in provider changed")
	}
	const config = `model_provider="local"
model="fixture-model"
[model_providers.local]
base_url="http://127.0.0.1:9001/v1"
wire_api="responses"
env_key="SUB2API_API_KEY"
`
	write(config)
	for _, key := range []string{"relay-fixture", "rotated-fixture"} {
		t.Setenv(globalRelayKeyVar, key)
		m, err := load()
		if err != nil || m == nil || m.key() != key || m.endpoint != "http://127.0.0.1:9001/v1/responses" || m.defaultModel != "fixture-model" {
			t.Fatal("account provider not selected")
		}
		if os.Getenv(globalRelayKeyVar) != key {
			t.Fatal("ordinary Codex lost its credential")
		}
	}
	for _, bad := range []string{"", "official-fixture", "two words"} {
		t.Setenv(globalRelayKeyVar, bad)
		reject()
	}
	t.Setenv(globalRelayKeyVar, "relay-fixture")
	for _, bad := range []string{
		"[", config + "requires_openai_auth=true",
		"profile='other'\n" + config,
		strings.Replace(config, globalRelayKeyVar, "UNRELATED_TEST_VARIABLE", 1),
		strings.Replace(config, globalRelayKeyVar, "OPENAI_API_KEY", 1),
		strings.Replace(config, "127.0.0.1", "192.0.2.1", 1),
		strings.Replace(config, "9001/v1", "9001/v1?other", 1),
	} {
		write(bad)
		reject()
	}
	write(config)
	t.Setenv(proxyURLVar, "http://127.0.0.1:9900/responses")
	reject() // An incomplete explicit handoff cannot take the account key.
	os.Unsetenv(proxyURLVar)
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	reject()
	t.Setenv(proxyURLVar, "http://127.0.0.1:9900/responses")
	t.Setenv(proxyKeyVar, "explicit-fixture")
	if m, err := load(); err != nil || m == nil || m.key() != "explicit-fixture" || m.endpoint != os.Getenv(proxyURLVar) {
		t.Fatal("explicit route did not override account settings")
	}
}

func TestGlobalResponsesServiceCredential(t *testing.T) {
	resolve, _ := syntheticProvider(t, "http://127.0.0.1:8999/v1")
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	t.Setenv(proxyCredentialVar, "systemd")
	t.Setenv(proxyKeyVar, "")
	os.Unsetenv(proxyKeyVar)
	root := t.TempDir()
	reject := func() {
		t.Helper()
		if m, err := takeProjectResponsesProxy(resolve, root); m != nil || err != errProjectModel {
			t.Fatal("invalid credential source accepted")
		}
	}
	for _, dir := range []string{"/run/credentials/demo.service", fmt.Sprintf("/run/user/%d/credentials/demo.service", os.Geteuid())} {
		t.Setenv("CREDENTIALS_DIRECTORY", dir)
		path := filepath.Join(root, dir, "multica-project-responses-key")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		reject()
		write := func(value string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, bad := range []string{"", "official-fixture\n", "two\nlines", "trailing ", strings.Repeat("x", 8193)} {
			write(bad)
			reject()
		}
		for _, key := range []string{"first-fixture", "rotated-fixture"} {
			write(key + "\n")
			m, err := takeProjectResponsesProxy(resolve, root)
			if err != nil || m == nil || m.key() != key || m.endpoint != "http://127.0.0.1:8999/v1/responses" {
				t.Fatal("failed to load credential on startup")
			}
			if _, set := os.LookupEnv(proxyKeyVar); set {
				t.Fatal("credential exported to children")
			}
		}
		t.Setenv(proxyKeyVar, "ambiguous-fixture")
		reject()
		t.Setenv(proxyCredentialVar, "UNRELATED_TEST_VARIABLE")
		reject()
		t.Setenv(proxyCredentialVar, "systemd")
		t.Setenv("CREDENTIALS_DIRECTORY", "/run/credentials/../credentials/demo.service")
		reject()
		t.Setenv("CREDENTIALS_DIRECTORY", dir)
		if err := os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".original"); err != nil {
			t.Fatal(err)
		}
		for _, link := range []func(string, string) error{os.Link, os.Symlink} {
			if err := link(path+".original", path); err != nil {
				t.Fatal(err)
			}
			reject()
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestGlobalResponsesForward(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/v1/responses" || r.Header.Get("Authorization") != "Bearer independent-fixture" {
			t.Error("incorrect destination or key")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: ok\n\n")
	}))
	defer proxy.Close()
	resolve, path := syntheticProvider(t, proxy.URL+"/v1/")
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	t.Setenv(proxyKeyVar, "independent-fixture")
	model, err := takeProjectResponsesProxy(resolve, "/")
	if err != nil || model == nil {
		t.Fatal("valid configuration rejected")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/responses", nil)
	req.Host = "session"
	req.Header.Set("Authorization", "Bearer session-key")
	w := httptest.NewRecorder()
	model.handler(t.Context(), "session", "session-key").ServeHTTP(w, req)
	if w.Code != 200 || w.Body.String() != "data: ok\n\n" || !w.Flushed {
		t.Fatal("stream failed")
	}
}

func TestGlobalResponsesRejects(t *testing.T) {
	resolve, path := syntheticProvider(t, "http://127.0.0.1:8999")
	t.Setenv("OPENAI_API_KEY", "official-fixture")
	reject := func() {
		t.Helper()
		if m, err := takeProjectResponsesProxy(resolve, "/"); m != nil || err != errProjectModel {
			t.Fatal("invalid configuration allowed")
		}
	}
	t.Setenv(proxyKeyVar, "")
	os.Unsetenv(proxyKeyVar)
	reject()
	t.Setenv(proxyKeyVar, "official-fixture")
	reject()
	t.Setenv(proxyURLVar, "http://127.0.0.1:9000/responses")
	t.Setenv(proxyKeyVar, "independent-fixture")
	reject()
	os.Unsetenv(proxyURLVar)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "[", strings.Repeat("x", 1<<20+1), strings.Replace(string(data), "selected", "absent", 1), strings.ReplaceAll(string(data), "responses", "chat"), string(data) + "requires_openai_auth=true", strings.Replace(string(data), "127.0.0.1", "localhost", 1), strings.Replace(string(data), "8999", "8999/other", 1)} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(proxyKeyVar, "independent-fixture")
		reject()
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, filepath.Dir(path)} {
		if err = os.Chmod(name, 0777); err != nil {
			t.Fatal(err)
		}
		t.Setenv(proxyKeyVar, "independent-fixture")
		reject()
		if err = os.Chmod(name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		if err = link(path+".original", path); err != nil {
			t.Fatal(err)
		}
		t.Setenv(proxyKeyVar, "independent-fixture")
		reject()
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Dir(filepath.Dir(path)))
	t.Setenv("CODEX_HOME", filepath.Dir(path))
	if _, err = globalResponsesEndpoint(path + ".original"); err != errProjectModel {
		t.Fatal("untrusted override")
	}
}
