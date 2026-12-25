package wecom

import (
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Only a timed grant can span runs. Keep every other identity and route
// dimension, including the /clear generation and the exact MCP server name.
type browserGrantKey struct {
	scope  controlScope
	server string
}

// The options that were offered for a particular validated request. Only
// read calls may use the task/30m modes. Automation is always opt-in.
type browserAccess struct {
	server           string
	read, automation bool
}

func (a browserAccess) permits(mode string) bool {
	switch mode {
	case "auto":
		return a.automation
	case "task", "30m":
		return a.read
	}
	return false
}

type browserGrant struct {
	mode            string
	origin          pgtype.UUID
	issued, expires time.Time
}

func (s controlScope) timedBrowserScope() bool {
	return s.attempt == 1 && s.contextRevision > 0 && !s.createdAt.IsZero()
}

func (s controlScope) browserKey(server string, timed bool) browserGrantKey {
	if timed {
		s.task = pgtype.UUID{}
		s.createdAt = time.Time{}
	}
	return browserGrantKey{s, server}
}

func (c *Controls) grantedLocked(s controlScope, access browserAccess) bool {
	now := time.Now()
	run := c.grants[s.browserKey(access.server, false)]
	if now.Before(run.expires) && access.permits(run.mode) {
		return true
	}
	if !access.read || !s.timedBrowserScope() {
		return false
	}
	g := c.grants[s.browserKey(access.server, true)]
	// Never include an earlier queued run in a later authorization.
	return now.Before(g.expires) && (s.task == g.origin || s.createdAt.After(g.issued))
}

func (c *Controls) grantLocked(s controlScope, server, mode string) {
	timed := mode == "30m"
	// Every exchange still requires the live head run. Bound retention even
	// if a terminal event is lost or this private chat is never used again.
	ttl := 24 * time.Hour
	if timed {
		ttl = 30 * time.Minute
	}
	now := time.Now()
	key := s.browserKey(server, timed)
	g := browserGrant{mode: mode, origin: s.task, issued: now, expires: now.Add(ttl)}
	c.grants[key] = g
	time.AfterFunc(ttl, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.grants[key] == g {
			delete(c.grants, key)
		}
	})
	// A single scoped approval also settles eligible requests already in
	// flight. A prior denial or explicit one-shot decision always wins.
	for _, r := range c.pending {
		if r.scope == s && r.browser.server == server && r.browser.permits(mode) && r.decision.Decision == "" && now.Before(r.expires) {
			r.viaGrant = true
			r.decision.Decision = "approve"
		}
	}
}

// An idle DM can revoke across all its runtimes. /stop also invalidates
// every outstanding poll token for the run it actually cancelled.
func (c *Controls) revoke(s controlScope) {
	sameDM := func(other controlScope) bool {
		return s.installation == other.installation && s.workspace == other.workspace &&
			s.user == other.user && s.chat == other.chat && s.sender == other.sender
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.grants {
		if sameDM(key.scope) {
			delete(c.grants, key)
		}
	}
	for code, r := range c.pending {
		if sameDM(r.scope) && (r.viaGrant || (s.task.Valid && s.task == r.scope.task)) {
			delete(c.pending, code)
		}
	}
}
