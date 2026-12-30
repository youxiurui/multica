package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/projectpermit"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Keep the generic worktree, credentials, tools and fresh-session retries
// out of the mounted project launch.
func (d *Daemon) runMountedChat(ctx context.Context, t Task, provider string, logger *slog.Logger) (TaskResult, error) {
	denied := errors.New("isolated project chat unavailable")
	if !t.StartClaimSupported || t.ProjectPermitFingerprint == "" || provider != "codex" || t.ID == "" || t.ChatMessage == "" || t.ProjectArchived || t.QuickCreatePrompt != "" || t.IsLeaderTask || t.IssueID != "" || len(t.Agent.CustomArgs) > 0 || len(t.Agent.CustomEnv) > 0 {
		return TaskResult{}, denied
	}
	a, err := localDirectoryAssignmentForTask(t, d.cfg.DaemonID)
	if err != nil || a == nil {
		return TaskResult{}, denied
	}
	direct := !projectpermit.SignedPolicy()
	var expiry time.Time
	var mountIdentity string
	if !direct {
		p, err := projectpermit.Load(t.ChatSessionID)
		if err != nil || p.Fingerprint != t.ProjectPermitFingerprint || matchProjectPermit(t, d.cfg.DaemonID, p) != nil {
			return TaskResult{}, denied
		}
		expiry = p.ExpiresAt.Time
		mountIdentity = p.MountIdentity
	}
	executable := os.Getenv("MULTICA_PROJECT_CODEX")
	if executable == "" {
		executable = d.agents()["codex"].Path
	}
	original, err := os.Lstat(a.RealPath)
	if err != nil || !original.IsDir() {
		return TaskResult{}, denied
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	reaped := make(chan bool, 1)
	root := a.RealPath
	cfg := agent.Config{
		ProjectInPlace:       direct,
		ProjectMountIdentity: mountIdentity,
		ExecutablePath:       executable,
		Logger:               logger,
		TaskID:               t.ID,
		RuntimeID:            t.RuntimeID,
		CodexProjectRoot:     root,
		ProjectHistory:       d.projectHistory(t, root),
		CodexInteraction: func(req protocol.TaskInteraction) protocol.TaskDecision {
			return d.client.taskInteraction(ctx, t.ID, req)
		},
	}
	cfg.ProjectProcessReaped = func(ok bool) {
		select {
		case reaped <- ok:
		default:
		}
	}
	cfg.ProjectFile = func(req agent.ProjectFileRequest, current func() bool) (string, error) {
		return projectFile(t, d.cfg.DaemonID, req, func() bool { return ctx.Err() == nil && current() }, cfg.CodexInteraction)
	}
	backend, cleanup, err := agent.NewMountedProject(ctx, cfg, d.projectModel)
	if err != nil {
		return TaskResult{}, err
	}
	defer cleanup()
	if _, err = d.client.StartTask(ctx, t); err != nil {
		return TaskResult{}, err
	}
	valid := func() bool {
		if direct {
			info, err := os.Lstat(root)
			return err == nil && os.SameFile(info, original) && !projectpermit.SignedPolicy()
		}
		live, e := projectpermit.Load(t.ChatSessionID)
		return e == nil && live.Fingerprint == t.ProjectPermitFingerprint && matchProjectPermit(t, d.cfg.DaemonID, live) == nil
	}
	if !valid() {
		// No process has been launched yet.
		return TaskResult{}, d.interruptProject(ctx, t, logger, true)
	}
	stop := watchProjectRun(ctx, cancel, expiry, 2*time.Second, valid, func(check context.Context) bool { return d.client.projectAccess(check, t, false) })
	defer stop()
	opts := agent.ExecOptions{Cwd: root, ResumeSessionID: t.PriorSessionID, ResumeExpected: t.PriorSessionID != "", Model: t.Agent.Model}
	res, _, err := d.executeAndDrain(ctx, backend, t.ChatMessage, opts, logger, t.ID, "", new(atomic.Int32))
	stop()
	if errors.Is(context.Cause(ctx), errProjectInterrupted) {
		// The stream can close before the process group has been reaped.
		var confirmed bool
		select {
		case confirmed = <-reaped:
		case <-time.After(15 * time.Second):
		}
		return TaskResult{}, d.interruptProject(ctx, t, logger, confirmed)
	}
	if err != nil {
		return TaskResult{}, err
	}
	if res.Status != "completed" || res.ProjectResumeSHA256 == "" || res.SessionID == "" {
		return TaskResult{}, errors.New("isolated project turn failed or did not produce a checkpoint")
	}
	return TaskResult{Status: res.Status, Comment: res.Output, SessionID: res.SessionID, WorkDir: root, ProjectResumeSHA256: res.ProjectResumeSHA256}, nil
}

var errProjectInterrupted = errors.New("project permission unavailable during execution")

func (c *Client) projectAccess(ctx context.Context, t Task, stop bool) bool {
	req := protocol.ProjectAccessRequest{Runtime: t.RuntimeID, Dispatched: t.DispatchedAt, Chat: t.ChatSessionID, Fingerprint: t.ProjectPermitFingerprint, Stop: stop}
	var reply struct{ Allowed, Cancelled bool }
	err := c.postJSON(ctx, "/api/daemon/tasks/"+t.ID+"/project-access", req, &reply)
	return err == nil && ((stop && reply.Cancelled) || (!stop && reply.Allowed))
}

// Only this invocation owns cancel. Never look up the current runner by task ID.
func watchProjectRun(ctx context.Context, cancel context.CancelCauseFunc, expiry time.Time, interval time.Duration, local func() bool, remote func(context.Context) bool) func() {
	watch, end := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(interval)
		defer tick.Stop()
		var expired <-chan time.Time
		if !expiry.IsZero() {
			deadline := time.NewTimer(time.Until(expiry))
			defer deadline.Stop()
			expired = deadline.C
		}
		for {
			select {
			case <-watch.Done():
				return
			case <-expired:
				cancel(errProjectInterrupted)
				return
			case <-tick.C:
				if !local() {
					cancel(errProjectInterrupted)
					return
				}
				check, finish := context.WithDeadline(watch, minTime(expiry, time.Now().Add(interval)))
				ok := remote(check)
				finish()
				if !ok && watch.Err() == nil {
					cancel(errProjectInterrupted)
					return
				}
			}
		}
	}()
	return func() { end(); <-done }
}

func minTime(a, b time.Time) time.Time {
	if !a.IsZero() && a.Before(b) {
		return a
	}
	return b
}

// A cancellation response is not evidence that the process tree exited.
func (d *Daemon) interruptProject(ctx context.Context, t Task, logger *slog.Logger, reaped bool) error {
	report, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	accepted := d.client.projectAccess(report, t, true)
	logger.Warn("project permission lost", "cancellation_recorded", accepted, "process_tree_reaped", reaped)
	if accepted {
		ack := TaskCancelAck{ProcessCleanupConfirmed: &reaped}
		if !reaped {
			ack.FailureReason = taskfailure.ReasonProcessCleanupUnconfirmed.String()
		}
		if err := d.client.AckTaskCancelled(report, t.ID, ack); err != nil {
			logger.Warn("project cleanup acknowledgement failed", "error", err)
		}
	}
	return errProjectInterrupted
}
