package agent

import (
	"fmt"
	"github.com/google/uuid"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectHistoryBinding(t *testing.T) {
	h := ProjectHistory{Store: filepath.Join(t.TempDir(), "history"), Root: t.TempDir(), Device: "device", Workspace: "workspace", User: "user", Runtime: "runtime", Agent: "agent", Project: "project", Chat: "chat"}
	thread := uuid.NewString()
	raw := []byte(fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, thread, h.Root))
	digest, err := h.Save(thread, raw)
	if err != nil {
		t.Fatal(err)
	}
	h.Thread, h.Digest = thread, digest
	if _, err = h.Load(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"device", "user", "chat", "project", "runtime", "digest"} {
		other := h
		switch key {
		case "device":
			other.Device = "other"
		case "user":
			other.User = "other"
		case "chat":
			other.Chat = "other"
		case "project":
			other.Project = "other"
		case "runtime":
			other.Runtime = "other"
		case "digest":
			other.Digest = ""
		}
		if _, err = other.Load(); err == nil {
			t.Fatal(key)
		}
	}
	if err = os.Rename(h.Root, h.Root+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(h.Root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = h.Load(); err == nil {
		t.Fatal("directory replaced")
	}
}
