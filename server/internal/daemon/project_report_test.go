package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProjectReportReplay(t *testing.T) {
	digest := strings.Repeat("a", 64)
	record, err := persistedTerminalReport(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "fixture", sessionID: "thread", projectResumeSHA256: digest}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	report, err := record.terminalReport()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data map[string]any
		if json.NewDecoder(r.Body).Decode(&data) != nil || data["project_resume_sha256"] != digest || data["session_id"] != "thread" {
			t.Error("digest not preserved")
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	if err := NewClient(server.URL).completeTaskWithRetrySchedule(t.Context(), report.taskID, "", "", report.sessionID, "", false, "", "", report.projectResumeSHA256, []time.Duration{0}); err != nil {
		t.Fatal(err)
	}
}
