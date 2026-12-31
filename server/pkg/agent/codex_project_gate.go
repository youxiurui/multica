package agent

import (
	"context"
	"errors"
)

// A task payload cannot create the private launch session. Reject before
// resolving a CLI, and never enter the generic new-thread retry path.
func (b *codexBackend) executeProject(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	if b.projectSession == nil || b.cfg.CodexInteraction == nil || len(b.cfg.LaunchPrefix) > 0 || len(opts.CustomArgs) > 0 || len(opts.ExtraArgs) > 0 || b.cfg.WarmPool != nil || len(b.cfg.Env) > 0 || len(opts.McpConfig) > 0 || opts.PrepareSessionMCP != nil || opts.Cwd != b.cfg.CodexProjectRoot {
		return nil, errors.New("native Codex project isolation has not been verified")
	}
	pinned := b.projectSession.history
	// Native sessions require a pinned history, including on the first turn.
	if b.projectSession.model == nil || pinned != nil || b.cfg.ProjectHistory != nil {
		if pinned == nil || b.cfg.ProjectHistory == nil || *pinned != *b.cfg.ProjectHistory || pinned.Thread != opts.ResumeSessionID || opts.ResumeExpected != (pinned.Thread != "") {
			return nil, errHistory
		}
	}
	if opts.ResumeExpected && opts.ResumeSessionID == "" {
		return nil, errors.New("missing original Codex thread")
	}
	if err := b.projectSession.checkTree(opts.Cwd); err != nil {
		return nil, err
	}
	if m := b.projectSession.model; m != nil && opts.Model == "" {
		opts.Model = m.defaultModel
	}
	return b.executeOnce(ctx, prompt, opts, 1)
}
