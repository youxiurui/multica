//go:build agentintegration && linux

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ProjectSmokeTurn imports only a single rollout into a newly generated home.
// The integration harness supplies a trusted loopback model and synthetic data.
func ProjectSmokeTurn(ctx context.Context, root, endpoint, thread, prompt string, history ProjectHistory) (string, string, error) {
	bad := errors.New("invalid project smoke session")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Port() == "" || os.Getenv("MULTICA_RUN_REAL_AGENT_SMOKE") != "1" || history.Thread != thread || history.Root != root {
		return "", "", bad
	}
	cmd := exec.CommandContext(ctx, "codex", "app-server", "--listen", "stdio://")
	launcher := cmd.Path
	cmd.Dir = root
	s, err := newProjectSession(cmd, root, &history)
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(s.home)
	s.model = fixtureModel(endpoint)
	b := codexBackend{projectSession: s, cfg: Config{ProjectHistory: &history, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ExecutablePath: launcher, CodexProjectRoot: root, CodexInteraction: func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{Decision: "deny"} }}}
	run, err := b.Execute(ctx, prompt, ExecOptions{Model: "gpt-5", Cwd: root, ResumeSessionID: thread, ResumeExpected: thread != "", Timeout: 12 * time.Second})
	if err != nil {
		return "", "", err
	}
	for range run.Messages {
	}
	result := <-run.Result
	if result.Status != "completed" || result.SessionID == "" || (thread != "" && result.SessionID != thread) {
		return "", "", fmt.Errorf("turn failed: %.200s", result.Error)
	}
	if result.ProjectResumeSHA256 == "" {
		return "", "", bad
	}
	return result.SessionID, result.ProjectResumeSHA256, nil
}
