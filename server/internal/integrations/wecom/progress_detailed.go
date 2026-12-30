package wecom

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Unknown modes keep the original, narrower transcript projection.
func progressMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_WECOM_PROGRESS_MODE"))) {
	case "", "detailed":
		return "detailed"
	case "live":
		return "live"
	}
	return "compact"
}

// Some clients render accepted frames without a fold. Keep their live
// updates and chat link while omitting the final activity altogether.
func detailedProgress() bool  { return progressMode() != "compact" }
func showFinalActivity() bool { return progressMode() == "detailed" }

func progressChatLink(ctx context.Context, q transcriptLookup, h streamHandle, workspace, session pgtype.UUID) string {
	if !detailedProgress() || h.Level != progressLevelDetail || h.ChatType != chatTypeSingleInt || !workspace.Valid || !session.Valid {
		return ""
	}
	return chatSessionLink(ctx, q, h.Locale, workspace, session)
}

func chatSessionLink(ctx context.Context, q transcriptLookup, locale Locale, workspace, session pgtype.UUID) string {
	base := inboxAppURL()
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(base, "()<> \r\n") {
		return ""
	}
	// Prefer the canonical slug, with the same UUID fallback as inboxItemLink.
	segment := util.UUIDToString(workspace)
	if q != nil {
		lookup, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		if ws, err := q.GetWorkspace(lookup, workspace); err == nil && ws.Slug != "" {
			segment = url.PathEscape(ws.Slug)
		}
	}
	return fmt.Sprintf("[%s](%s/%s/chat?session=%s)", copyFor(locale).Progress.ResultLink, base, segment, util.UUIDToString(session))
}

// Codex emits this UI marker as commentary. Match the complete directive
// after joining fragments, before the public note is compacted or truncated.
var browserCompleteMarker = regexp.MustCompile(`::browser-complete\{title="([^"\\\r\n]|\\.)*"\}`)

// Read only on the owning replica, after the per-round permission check.
// Plain text alone never triggers a read. A tool invocation commits its
// preceding explanation; trailing text belongs to a possible final answer.
func readBubbleSteps(ctx context.Context, q transcriptLookup, id pgtype.UUID, after int32, h streamHandle, c copyPack) ([]progressStep, int32, error) {
	if h.Level != progressLevelDetail || h.ChatType != chatTypeSingleInt {
		return nil, after, nil
	}
	through := after
	var steps []progressStep
	if !detailedProgress() {
		rows, err := q.ListTaskProgressSince(ctx, db.ListTaskProgressSinceParams{TaskID: id, AfterSeq: after})
		if err != nil {
			return nil, after, err
		}
		for _, r := range rows {
			if step, ok := stepFromMessage(messageFromRow(r)); ok {
				steps = append(steps, step)
			}
			through = max(through, r.Seq)
		}
		return steps, through, nil
	}
	rows, err := q.ListTaskMessagesSince(ctx, db.ListTaskMessagesSinceParams{TaskID: id, Seq: after})
	if err != nil {
		return nil, after, err
	}
	const maxNoteBytes = 4096
	var note strings.Builder
	for _, r := range rows {
		if r.Type == "text" {
			// Join fragments before masking. Never expose a cut-off token.
			if note.Len() <= maxNoteBytes {
				note.WriteString(r.Content.String[:min(len(r.Content.String), maxNoteBytes+1-note.Len())])
			}
			continue
		}
		through = max(through, r.Seq)
		// A tool's public preamble may be followed by a plan or summary
		// event. Keep it until the tool call commits it.
		if r.Type == "tool_use" && note.Len() > 0 && note.Len() <= maxNoteBytes {
			if text := safeFragment(browserCompleteMarker.ReplaceAllString(note.String(), " ")); text != "" {
				steps = append(steps, progressStep{kind: progressSummary, arg: fmt.Sprintf(c.Progress.Note, text)})
			}
		}
		if r.Type != "thinking" && r.Type != "plan" {
			note.Reset()
		}
		if r.Type == "tool_result" {
			steps = append(steps, progressStep{kind: progressSummary, arg: "↳ " + resultSummary(r, c.Progress)})
			continue
		}
		msg := taskMessage{msgType: r.Type, tool: r.Tool.String, content: r.Content.String}
		if r.Type == "tool_use" {
			if name := browserTool(msg.tool); name != "" {
				steps = append(steps, progressStep{kind: progressSummary, arg: browserStep(name, c.Progress)})
				continue
			}
			_ = json.Unmarshal(r.Input, &msg.input)
		}
		if step, ok := stepFromMessage(msg); ok {
			if step.kind == progressError {
				step = progressStep{kind: progressSummary, arg: "⚠ " + step.line(c, h.Level)}
			}
			if step.kind == progressCommand {
				step = shortCommand(step, msg.input, c.Progress)
			}
			steps = append(steps, step)
		}
	}
	return steps, through, nil
}

var shellWrapper = regexp.MustCompile(`(?i)^\s*["']?(?:[^"\r\n]*[\\/])?(powershell|pwsh|cmd)(?:\.exe)?["']?\s+(?:(?:-noprofile|-noninteractive|-nologo|/d|/s)\s+)*(?:-command|-c|/c)\s+`)
var directoryCommand = regexp.MustCompile(`(?i)\bGet-ChildItem\b|^dir(?:\s|$)`)

// Only recognize operations. Avoid evaluating shell input or forwarding
// unrecognized script bodies and embedded arguments.
func shortCommand(step progressStep, input map[string]any, p progressCopy) progressStep {
	var raw string
	for _, key := range []string{"command", "cmd", "script", "command_line", "commandline"} {
		if s, _ := input[key].(string); strings.TrimSpace(s) != "" {
			raw = strings.TrimSpace(s)
			break
		}
	}
	prefix := shellWrapper.FindStringSubmatch(raw)
	if prefix == nil {
		return step
	}
	body := strings.Trim(strings.TrimSpace(raw[len(prefix[0]):]), "'\"")
	shell := "PowerShell"
	if strings.EqualFold(prefix[1], "cmd") {
		shell = "CMD"
	}
	text := fmt.Sprintf(p.Script, shell)
	switch {
	case directoryCommand.MatchString(body):
		text = p.Listing
	case strings.HasPrefix(strings.ToLower(body), "get-content "):
		text = p.ReadContent
	case strings.HasPrefix(strings.ToLower(body), "select-string "):
		text = p.SearchText
	case !strings.ContainsAny(body, "\r\n;&|<>$()") && len(body) > 0:
		// Display the operation only, even if arguments contain secrets.
		fields := strings.Fields(body)
		if len(fields) > 1 && fields[0] == "git" {
			switch fields[1] {
			case "status", "diff", "log", "show", "branch", "add", "commit", "push", "pull", "fetch":
				return progressStep{kind: progressCommand, arg: "git " + fields[1]}
			}
		}
	}
	return progressStep{kind: progressSummary, arg: text}
}

// A result does not carry a reliable exit code. Report counts, never stdout,
// filenames, or inferred success. Errors have their own transcript events.
func resultSummary(row db.TaskMessage, p progressCopy) string {
	tool := row.Tool.String
	if name := browserTool(tool); name != "" {
		out := strings.ToLower(strings.TrimSpace(row.Output.String))
		switch {
		case strings.Contains(out, "user rejected mcp tool call"), strings.HasPrefix(out, "declined"), strings.HasPrefix(out, "rejected"):
			return p.BrowserDenied
		case strings.Contains(out, "timed out"), strings.Contains(out, "timeout"):
			return p.BrowserTimeout
		case strings.HasPrefix(out, "failed"), strings.HasPrefix(out, "error"), strings.Contains(out, "\nerror:"):
			return p.BrowserFailed
		case out == "completed" || strings.HasPrefix(out, "completed\n"):
			return p.BrowserDone
		}
		return fmt.Sprintf(p.ToolDone, name)
	}
	if !toolIdentifier.MatchString(tool) || redactSecrets(tool) != tool {
		tool = p.GenericTool
	}
	if progressKindByTool[strings.ToLower(tool)] != progressCommand {
		return fmt.Sprintf(p.ToolDone, tool)
	}
	tool = p.CommandResult
	output := strings.TrimSpace(row.Output.String)
	suffix := ""
	if row.OutputTruncated.Bool {
		suffix = p.Partial
	}
	if output == "" {
		return fmt.Sprintf(p.NoOutput, tool) + suffix
	}
	files, dirs, links := 0, 0, 0
	for line := range strings.SplitSeq(output, "\n") {
		switch {
		case strings.HasPrefix(line, "FILE "):
			files++
		case strings.HasPrefix(line, "DIR "):
			dirs++
		case strings.HasPrefix(line, "LINK "):
			links++
		default:
			return fmt.Sprintf(p.OutputLines, tool, strings.Count(output, "\n")+1) + suffix
		}
	}
	return fmt.Sprintf(p.Entries, tool, files, dirs, links) + suffix
}
