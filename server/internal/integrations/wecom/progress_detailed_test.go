package wecom

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestWeComDetailOnTheWire(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "")
	rig := newProgressRig(t)
	rig.running(t, "REQ-A", "task-1")
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "List workspace files. token="})
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "private123"})
	if rig.q.transcript.readCount() != 0 {
		t.Fatal("text woke the lane")
	}
	rig.toolCall(t, "task-1", "exec_command", map[string]any{"command": "\"C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe\" -Command '$root=Get-Location; Get-ChildItem $root -Force'"})
	got := rig.lastRefresh(t)
	if !strings.Contains(got, "List workspace files") || !strings.Contains(got, "正在列出目录内容") || strings.Contains(got, "private123") || strings.Contains(got, "powershell.exe") {
		t.Fatalf("step: %s", got)
	}
	rig.tick()
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "tool_result", Tool: "exec_command", Output: "FILE private.txt\nDIR secrets\nDIR data"})
	got = rig.lastRefresh(t)
	if !strings.Contains(got, "文件 1，目录 2") || strings.Contains(got, "private.txt") || strings.Contains(got, "secrets") {
		t.Fatalf("result: %s", got)
	}
	rig.tick()
	rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "final answer"})
	if strings.Contains(rig.lastRefresh(t), "final answer") {
		t.Fatal("leaked the answer")
	}
}

func TestWeComDetailAudienceAndMode(t *testing.T) {
	for _, mode := range []string{"compact", "unknown", "detailed"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MULTICA_WECOM_PROGRESS_MODE", mode)
			rig := newProgressRig(t)
			if mode == "detailed" {
				rig.chatType = channel.ChatTypeGroup
			}
			rig.running(t, "REQ-A", "task-1")
			rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: "private commentary"})
			rig.toolCall(t, "task-1", "exec_command", map[string]any{"command": "cmd.exe /c dir"})
			rig.tick()
			rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "tool_result", Tool: "exec_command", Output: "sensitive"})
			if mode == "detailed" {
				if len(rig.refreshes(t)) != 0 || rig.q.transcript.readCount() != 0 {
					t.Fatal("group received progress")
				}
			} else if got := rig.lastRefresh(t); !strings.Contains(got, "cmd.exe /c dir") || strings.Contains(got, "private") || rig.q.transcript.readCount() != 1 {
				t.Fatalf("compact: %s", got)
			}
		})
	}
}

func TestWeComDetailSafeResults(t *testing.T) {
	p := copyFor(LocaleEn).Progress
	row := db.TaskMessage{}
	row.Tool.String = "exec_command"
	row.Output.String = "Authorization: Bearer hidden\nprivate path"
	row.OutputTruncated.Bool = true
	if got := resultSummary(row, p); got != "Command returned 2 lines (truncated)" {
		t.Fatal(got)
	}
	row.Tool.String = "Read"
	if got := resultSummary(row, p); got != "Read returned a result" {
		t.Fatal(got)
	}
	for cmd, want := range map[string]string{
		"cmd.exe /c dir /a": "Listing directory contents",
		"pwsh -NoProfile -Command Get-Content confidential": "Reading file contents",
		"powershell -Command 'git status --short'":          "Running git status",
		"cmd /c echo private":                               "Running a CMD script",
	} {
		if got := shortCommand(progressStep{}, map[string]any{"command": cmd}, p).line(copyFor(LocaleEn), progressLevelDetail); got != want {
			t.Errorf("%q: %q", cmd, got)
		}
	}
}

func TestWeComDetailChatLink(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	t.Setenv("WECOM_APP_URL", "https://app.example.org/")
	rig := newProgressRig(t)
	rig.q.workspace.Slug = "my-team"
	rig.q.workspace.ID = rig.instID
	rig.running(t, "REQ-A", "task-1")
	rig.answer(t, "summary", "task-1")
	frames := rig.conn.streamFrames(t)
	last := frames[len(frames)-1]
	if got, _ := last["content"].(string); last["finish"] != true || !strings.HasPrefix(got, "summary") || !strings.Contains(got, "本轮已完成") || !strings.Contains(got, "/my-team/chat?session=") {
		t.Fatalf("missing reply or link: %q", got)
	}
	h := streamHandle{ChatType: chatTypeSingleInt, Level: progressLevelDetail, Locale: LocaleZhHans}
	session := bubbleSessionID(t)
	link := func() string { return progressChatLink(context.Background(), rig.q, h, rig.instID, session) }
	if got := link(); got != "[查看完整会话](https://app.example.org/my-team/chat?session="+util.UUIDToString(session)+")" {
		t.Fatal(got)
	}
	h.Level = progressLevelNone
	if link() != "" {
		t.Fatal("link in restricted chat")
	}
	h.Level = progressLevelDetail
	h.ChatType = chatTypeGroupInt
	if link() != "" {
		t.Fatal("link in group")
	}
	h.ChatType = chatTypeSingleInt
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "compact")
	if link() != "" {
		t.Fatal("link in compact mode")
	}
}

func TestBrowserCompleteMarkerHiddenInProgressAndFinalFold(t *testing.T) {
	t.Setenv("MULTICA_WECOM_PROGRESS_MODE", "detailed")
	rig := newProgressRig(t)
	rig.running(t, "REQ-A", "task-1")
	for _, part := range []string{"Checking results.\n::browser-com", `plete{title="Checked \"page\""}`} {
		rig.report(t, "task-1", protocol.TaskMessagePayload{Type: "text", Content: part})
	}
	rig.toolCall(t, "task-1", "browser_tabs", nil)
	live := rig.lastRefresh(t)
	rig.answer(t, "Result", "task-1")
	frames := rig.conn.streamFrames(t)
	final, _ := frames[len(frames)-1]["content"].(string)
	for _, body := range []string{live, final} {
		if strings.Contains(body, "browser-complete") || strings.Contains(body, "Checked") || !strings.Contains(body, "Checking results.") {
			t.Fatalf("unexpected browser commentary %q", body)
		}
	}
}
