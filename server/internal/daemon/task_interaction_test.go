package daemon

import (
	"context"
	"encoding/json"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTaskInteraction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/tasks/abc/interaction" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("bad route")
			w.WriteHeader(403)
			return
		}
		var req protocol.TaskInteraction
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.Kind == "question" && req.Token == "" {
			json.NewEncoder(w).Encode(protocol.TaskDecision{Token: "opaque"})
			return
		}
		if req.Token != "opaque" || req.Detail != "" {
			t.Error("invalid poll")
		}
		json.NewEncoder(w).Encode(protocol.TaskDecision{Decision: "answer", Answer: "2"})
	}))
	defer server.Close()
	c := NewClient(server.URL)
	c.token = "test"
	in := protocol.TaskInteraction{Kind: "question", Detail: "Pick"}
	if res := c.taskInteraction(context.Background(), "abc", in); res.Answer != "2" {
		t.Fatal("response lost")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res := c.taskInteraction(ctx, "abc", in); res.Decision != "" {
		t.Fatal("accepted after cancel")
	}
}
