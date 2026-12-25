package wecom

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
)

// Browser arguments may contain page contents, scripts or a signed URL.
// Use only a known operation name in progress and the durable receipt.
func browserTool(tool string) string {
	if _, name, ok := mcpToolParts(tool); ok {
		tool = name
	}
	if strings.HasPrefix(tool, "browser_") && toolIdentifier.MatchString(tool) && redactSecrets(tool) == tool {
		return tool
	}
	return ""
}

func browserStep(tool string, p progressCopy) string {
	switch tool {
	case "browser_tabs":
		tool = p.BrowserTabs
	case "browser_find":
		tool = p.BrowserFind
	case "browser_snapshot":
		tool = p.BrowserSnapshot
	case "browser_navigate", "browser_navigate_back":
		tool = p.BrowserNavigate
	}
	return fmt.Sprintf(p.Browser, tool)
}

// The last frame replaces the live frames. Keep a bounded copy of the
// already sanitized actions, independent of the live scrolling window.
type activityHistory struct {
	first, last           []string
	firstBytes, lastBytes int
	omitted               bool
}

func (a *activityHistory) add(line string) {
	const firstLimit = 2400
	const lastLimit = 4800
	line = breakMemberLinks(defuseThinkTags(line))
	cost := len(line) + 4
	if len(a.last) == 0 && !a.omitted && a.firstBytes+cost <= firstLimit {
		a.first = append(a.first, line)
		a.firstBytes += cost
		return
	}
	a.last = append(a.last, line)
	a.lastBytes += cost
	for a.lastBytes > lastLimit {
		a.lastBytes -= len(a.last[0]) + 4
		a.last[0] = ""
		a.last = a.last[1:]
		a.omitted = true
	}
}

// Only catch up a scheduled trailing frame. Never wait for an in-flight
// progress read, and never fetch the whole transcript at the end of a run.
func (t roundTurn) finalActivity(ctx context.Context, source outboundQueries, task pgtype.UUID) string {
	h, f := t.Handle, t.feed
	if f == nil || !task.Valid || !showFinalActivity() || h.Level != progressLevelDetail || h.ChatType != chatTypeSingleInt || h.Unusable {
		return ""
	}
	f.mu.Lock()
	trailing := f.trailArmed
	f.mu.Unlock()
	after := t.folded[util.UUIDToString(task)]
	if q, ok := source.(transcriptLookup); ok && trailing && after > 0 {
		ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		c := copyFor(h.Locale)
		if steps, _, err := readBubbleSteps(ctx, q, task, after, h, c); err == nil {
			for _, step := range steps {
				f.fold(step, c, h.Level)
			}
		}
	}
	return f.receipt(h)
}

func (f *progressFeed) receipt(h streamHandle) string {
	if f == nil || !showFinalActivity() || h.Level != progressLevelDetail || h.ChatType != chatTypeSingleInt || h.Unusable {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.history
	if len(a.first)+len(a.last) == 0 {
		return ""
	}
	p := copyFor(h.Locale).Progress
	var b strings.Builder
	b.WriteString("\n\n**" + p.History + "**")
	for _, line := range a.first {
		b.WriteString("\n- " + line)
	}
	if a.omitted {
		b.WriteString("\n- … " + p.HistoryMore + " …")
	}
	for _, line := range a.last {
		b.WriteString("\n- " + line)
	}
	return b.String()
}
