package wecom

import (
	"strconv"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestBrowserActivityOnFinalFrame(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	t.Setenv("WECOM_APP_URL", "https://app.example.org")
	rig := newProgressRig(t)
	rig.q.workspace.ID = rig.instID
	rig.q.workspace.Slug = "my-team"
	rig.running(t, "REQ-A", "task-1")
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "Checking build"})
	rig.toolCall(t, "task-1", "browser_tabs", map[string]any{"url": "secret-path"})
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "tool_result", Tool: "browser_tabs", Output: "failed\nerror: user rejected MCP tool call\nsensitive"})
	const answer = "answer <think>user text</think> end"
	rig.answer(t, answer, "task-1")
	frames := rig.conn.streamFrames(t)
	got, _ := frames[len(frames)-1]["content"].(string)
	p := copyFor(LocaleZhHans).Progress
	history, visible, ok := strings.Cut(got, "</think>\n\n")
	if !ok || !strings.HasPrefix(history, "<think>**"+p.History+"**") ||
		strings.Count(got, "<think>") != 1 || strings.Count(got, "</think>") != 1 ||
		!strings.HasPrefix(visible, defuseThinkTags(answer)+"\n\n"+p.ReplyDone) ||
		!strings.Contains(visible, "/my-team/chat?session=") || strings.Contains(visible, p.BrowserTabs) {
		t.Fatalf("expected one fold above the visible answer and link: %q", got)
	}
	if !strings.Contains(got, "Checking build") || !strings.Contains(got, p.BrowserTabs) || !strings.Contains(got, p.BrowserDenied) || strings.Contains(got, "secret-path") || strings.Contains(got, "sensitive") {
		t.Fatal(got)
	}
}

func TestActivityNeverDisplacesAnswer(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	t.Setenv("WECOM_APP_URL", "https://app.example.org")
	for _, tc := range []struct {
		name, answer string
		refuse       bool
	}{
		{"no space", strings.Repeat("a", streamContentLimit-160), false},
		{"split", aLongAnswer(), false},
		{"plain fallback", "show the answer", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newProgressRig(t)
			rig.q.workspace.ID = rig.instID
			rig.q.workspace.Slug = "my-team"
			rig.running(t, "REQ-A", "task-1")
			rig.toolCall(t, "task-1", "browser_tabs", nil)
			if tc.refuse {
				rig.conn.refuseClosingCode = errcodeStreamExpired
			}
			rig.answer(t, tc.answer, "task-1")
			p := copyFor(LocaleZhHans).Progress
			want := tc.answer + "\n\n" + p.ReplyDone + " · [" + p.ResultLink + "](https://app.example.org/my-team/chat?session=" + bubbleSession + ")"
			if tc.refuse {
				pushes := rig.conn.pushes(t)
				if len(pushes) != 1 || pushText(pushes[0]) != want {
					t.Fatalf("unexpected fallback: %v", pushes)
				}
				return
			}
			got := readableInBubble(t, rig.bubbleRig)
			pieces := splitForWire(want)
			if len(got) != len(pieces) {
				t.Fatalf("got %d pieces, want %d", len(got), len(pieces))
			}
			for i := range pieces {
				if got[i] != pieces[i] {
					t.Fatalf("piece %d differs from the answer and link", i+1)
				}
			}
		})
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

func TestLiveProgressKeepsChatLinkWithoutFinalActivity(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "live")
	t.Setenv("WECOM_APP_URL", "https://app.example.org")
	rig := newProgressRig(t)
	rig.q.workspace.ID = rig.instID
	rig.q.workspace.Slug = "team"
	rig.running(t, "REQ-A", "task-1")
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "Checking progress"})
	rig.toolCall(t, "task-1", "browser_tabs", nil)
	if !strings.Contains(rig.lastRefresh(t), "Checking progress") {
		t.Fatal("missing live activity")
	}
	rig.answer(t, "Done", "task-1")
	frames := rig.conn.streamFrames(t)
	got, _ := frames[len(frames)-1]["content"].(string)
	if !strings.HasPrefix(got, "Done") || !strings.Contains(got, "/team/chat?session=") || strings.Contains(got, "Checking progress") || strings.Contains(got, "<think>") {
		t.Fatalf("expected answer and link only, got %q", got)
	}
}
