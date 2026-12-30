package daemon

import (
	"github.com/multica-ai/multica/server/pkg/protocol"
	"os"
	"path/filepath"
	"testing"
)

func TestChatPreviewBoundary(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(root, "ok"), []byte("hello"), 0600))
	must(os.WriteFile(filepath.Join(base, "outside"), []byte("other"), 0600))
	must(os.Symlink("../outside", filepath.Join(root, "link")))
	must(os.Link(filepath.Join(base, "outside"), filepath.Join(root, "hard")))
	must(os.WriteFile(filepath.Join(root, ".env"), []byte("hidden"), 0600))
	must(os.WriteFile(filepath.Join(root, "large"), make([]byte, 65537), 0600))
	for _, file := range []string{"../outside", "link", "hard", ".env", "large", "/etc", "./ok"} {
		if r := readChatPreview(protocol.ChatPreview{Directory: root, File: file}); r.Status == "ready" || r.Text != "" {
			t.Fatal(file)
		}
	}
	if r := readChatPreview(protocol.ChatPreview{Directory: root, File: "ok"}); r.Text != "hello" {
		t.Fatal(r)
	}
	must(os.Rename(root, root+"-moved"))
	must(os.Symlink(root+"-moved", root))
	if r := readChatPreview(protocol.ChatPreview{Directory: root, File: "ok"}); r.Status == "ready" {
		t.Fatal("root replaced")
	}
}
