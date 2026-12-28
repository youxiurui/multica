package agent

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const tabCleanupID = "MULTICA_TAB_CLEANUP_ID"

// A fresh stdio server can be terminated when Codex exits on Windows,
// without ever observing stdin EOF. Only the local Office adapter knows
// which Playwright pages it created. Ask it to drain before closing Codex.
type codexTabCleanup struct {
	id  string
	dir string
}

func (b *codexBackend) newTabCleanup() *codexTabCleanup {
	if runtime.GOOS != "windows" || b.cfg.CodexInteraction == nil || b.cfg.WarmPool != nil {
		return nil
	}
	return &codexTabCleanup{}
}

// Only modify the private decoded copy used to render this attempt's TOML.
// Never accept a path or a previous attempt's identifier from MCP config.
func (t *codexTabCleanup) bind(name string, server map[string]any) {
	if t == nil || name != "playwright_office" || server["url"] != nil || isCodexRemoteMcpServer(server) {
		return
	}
	command, _ := server["command"].(string)
	args, _ := server["args"].([]any)
	if command == "" || !slices.Contains(args, any("--extension")) || slices.Contains(args, any("--shared-browser-context")) {
		return
	}
	env, ok := server["env"].(map[string]any)
	if !ok && server["env"] != nil {
		return
	}
	if env == nil {
		env = make(map[string]any)
	}
	for key := range env {
		if strings.EqualFold(key, tabCleanupID) {
			delete(env, key)
		}
	}
	if t.id == "" {
		var nonce [16]byte
		rand.Read(nonce[:])
		t.id = hex.EncodeToString(nonce[:])
	}
	env[tabCleanupID] = t.id
	server["env"] = env
}

func (t *codexTabCleanup) prepare(logger *slog.Logger) {
	if t == nil || t.id == "" {
		return
	}
	cache, err := os.UserCacheDir()
	if err == nil && filepath.IsAbs(cache) {
		dir := filepath.Join(cache, "multica-tabs-"+t.id)
		if os.Mkdir(dir, 0700) == nil {
			t.dir = dir
			return
		}
	}
	logger.Warn("codex tab cleanup unavailable")
}

func (t *codexTabCleanup) discard() {
	if t == nil || t.dir == "" {
		return
	}
	for _, marker := range []string{"finish", "ready", "done", "incomplete"} {
		_ = os.Remove(filepath.Join(t.dir, marker))
	}
	_ = os.Remove(t.dir)
}

func (t *codexTabCleanup) marked(name string) bool {
	info, err := os.Lstat(filepath.Join(t.dir, name))
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}

// Only adapters with a tracked tab publish ready. Other tools and older
// launchers have no additional shutdown wait. A failed cleanup is never
// retried by tab number, and does not turn a completed task into a retry.
func (t *codexTabCleanup) finish(timeout time.Duration) string {
	if t == nil || t.dir == "" || !t.marked("ready") {
		return ""
	}
	f, err := os.OpenFile(filepath.Join(t.dir, "finish"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil || f.Close() != nil {
		return "unavailable"
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(30 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-deadline.C:
			return "timeout"
		case <-poll.C:
			if t.marked("incomplete") {
				return "incomplete"
			}
			if t.marked("done") {
				return "confirmed"
			}
		}
	}
}
