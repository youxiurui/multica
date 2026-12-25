package wecom

import (
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestBrowserActivityOnFinalFrame(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	rig := newProgressRig(t)
	rig.running(t, "REQ-A", "task-1")
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "Checking build"})
	rig.toolCall(t, "task-1", "browser_tabs", map[string]any{"url": "secret-path"})
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "tool_result", Tool: "browser_tabs", Output: "failed\nerror: user rejected MCP tool call\nsensitive"})
	rig.answer(t, "answer", "task-1")
	frames := rig.conn.streamFrames(t)
	got, _ := frames[len(frames)-1]["content"].(string)
	p := copyFor(LocaleZhHans).Progress
	if !strings.Contains(got, "Checking build") || !strings.Contains(got, p.BrowserTabs) || !strings.Contains(got, p.BrowserDenied) || strings.Contains(got, "secret-path") || strings.Contains(got, "sensitive") {
		t.Fatal(got)
	}
}

func TestActivityReceiptBoundaries(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	f := newProgressFeed(nil)
	p := copyFor(LocaleEn)
	h := streamHandle{ChatType: chatTypeSingleInt, Level: progressLevelDetail, Locale: LocaleEn}
	f.fold(progressStep{kind: progressThinking, arg: "excluded"}, p, h.Level)
	for i := 0; i < 300; i++ {
		f.fold(progressStep{kind: progressSummary, arg: "step-" + strconv.Itoa(i) + " " + strings.Repeat("a", 70)}, p, h.Level)
	}
	got := f.continued().receipt(h)
	if !strings.Contains(got, "step-0 ") || !strings.Contains(got, "step-299 ") || !strings.Contains(got, p.Progress.HistoryMore) || strings.Contains(got, "excluded") || len(got) > 7400 {
		t.Fatal(len(got))
	}
	h.ChatType = chatTypeGroupInt
	if f.receipt(h) != "" {
		t.Fatal("group saw receipt")
	}
	h.ChatType = chatTypeSingleInt
	h.Level = progressLevelNone
	if f.receipt(h) != "" {
		t.Fatal("restricted reader saw receipt")
	}
	h.Level = progressLevelDetail
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "compact")
	if f.receipt(h) != "" {
		t.Fatal("compact mode changed")
	}
}
