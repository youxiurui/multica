package agent

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCodexTabCleanupBinding(t *testing.T) {
	raw := json.RawMessage(`{"mcpServers":{
  "playwright_office":{"command":"node","args":["--extension"],"env":{"KEEP":"yes","multica_tab_cleanup_id":"previous"}},
  "other":{"command":"node","args":["--extension"]}
 }}`)
	var first, second codexTabCleanup
	for _, run := range []*codexTabCleanup{&first, &first, &second} {
		old := run.id
		block, _, err := renderCodexMcpServersBlock(raw, run)
		if err != nil || len(run.id) != 32 || old != "" && old != run.id || strings.Contains(block, "previous") ||
			strings.Count(block, tabCleanupID) != 1 || !strings.Contains(block, run.id) || !strings.Contains(block, "yes") {
			t.Fatalf("unexpected binding %q: %v", block, err)
		}
	}
	if first.id == second.id || !strings.Contains(string(raw), "previous") {
		t.Fatal("attempts must be independent")
	}
	for _, tc := range []string{
		`{"url":"https://example.invalid"}`,
		`{"command":"node","args":["--extension","--shared-browser-context"]}`,
		`{"command":"node","args":[]}`,
	} {
		var disabled codexTabCleanup
		_, _, err := renderCodexMcpServersBlock(json.RawMessage(`{"mcpServers":{"playwright_office":`+tc+`}}`), &disabled)
		if err != nil || disabled.id != "" {
			t.Fatalf("unexpected binding for %s: %v", tc, err)
		}
	}
}

func TestCodexTabCleanupHandshake(t *testing.T) {
	for _, result := range []string{"confirmed", "incomplete", "timeout", "unavailable", "idle"} {
		t.Run(result, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "run")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			run := codexTabCleanup{dir: dir}
			other := codexTabCleanup{dir: t.TempDir()}
			mark := func(dir, name string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			mark(other.dir, "done")
			if result != "idle" {
				mark(dir, "ready")
			}
			switch result {
			case "confirmed", "incomplete":
				ch := make(chan string, 1)
				go func() { ch <- run.finish(4 * time.Second) }()
				until := time.Now().Add(3 * time.Second)
				for !run.marked("finish") && time.Now().Before(until) {
					time.Sleep(5 * time.Millisecond)
				}
				if !run.marked("finish") {
					t.Fatal("missing finish marker")
				}
				if result == "confirmed" {
					mark(dir, "done")
				} else {
					mark(dir, "incomplete")
				}
				if got := <-ch; got != result {
					t.Fatalf("got %q, want %q", got, result)
				}
			case "idle":
				if run.finish(time.Second) != "" || run.marked("finish") {
					t.Fatal("inactive adapter received a signal")
				}
			default:
				if result == "unavailable" {
					mark(dir, "finish")
				}
				if got := run.finish(70 * time.Millisecond); got != result {
					t.Fatalf("got %q, want %q", got, result)
				}
			}
			run.discard()
			if _, err := os.Stat(dir); !os.IsNotExist(err) || !other.marked("done") || other.marked("finish") {
				t.Fatal("cleanup escaped its attempt")
			}
		})
	}
}

func TestCodexTabCleanupWindowsCache(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows cache layout")
	}
	cache := t.TempDir()
	t.Setenv("LocalAppData", cache)
	run := codexTabCleanup{id: strings.Repeat("a", 32)}
	run.prepare(slog.Default())
	defer run.discard()
	if run.dir != filepath.Join(cache, "multica-tabs-"+run.id) {
		t.Fatal("unexpected marker directory")
	}
}
