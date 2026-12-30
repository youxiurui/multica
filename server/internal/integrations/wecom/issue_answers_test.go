package wecom

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentquestion"
)

func TestIssueAnswerNumberAndOptions(t *testing.T) {
	item := map[string]any{"id": "00000000-0000-4000-8000-000000000400", "type": "agent_question", "title": "Choose", "body": "First or second?"}
	if body := buildInboxMarkdown(item, "", "", copyFor(LocaleZhHans)); !strings.Contains(body, "回答 1024 1") || !strings.Contains(body, "First or second?") {
		t.Fatal(body)
	}
	item["type"] = "new_comment"
	if copyFor(LocaleZhHans).Chat.issueAnswerHint(item) != "" {
		t.Fatal("ordinary comment offered an answer")
	}
	opts := []agentquestion.Option{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}
	p := agentquestion.Payload{Questions: []agentquestion.Question{
		{ID: "one", Type: "single", Options: opts}, {ID: "two", Type: "multiple", Options: opts}, {ID: "three", Type: "single", Options: opts},
	}}
	a, err := parseIssueAnswers(p, "2；1，2；自填 自定义 说明")
	if err != nil || len(a) != 3 || a[0].OptionIDs[0] != "b" || len(a[1].OptionIDs) != 2 || a[2].Other != "自定义 说明" {
		t.Fatal(a, err)
	}
	for _, invalid := range []string{"1", "1,2;1;2", "1;;2", "0;2;1", "1;3;2", "/approve 123;2;1"} {
		if _, err := parseIssueAnswers(p, invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}
