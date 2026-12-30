package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSingleFileReplacement(t *testing.T) {
	dir := t.TempDir()
	file, other := filepath.Join(dir, "file"), filepath.Join(dir, "other")
	for _, p := range []string{file, other} {
		if err := os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := approvedFile(file, "changed", func(string) bool {
		done := make(chan error, 1)
		go func() { done <- os.Rename(other, file) }()
		if e := <-done; e != nil {
			t.Fatal(e)
		}
		return true
	}); err == nil {
		t.Fatal("replacement accepted")
	}
	if data, e := os.ReadFile(file); e != nil || string(data) != "original" {
		t.Fatal("unexpected change")
	}
	if err := os.Symlink(file, other); err != nil {
		t.Fatal(err)
	}
	yes := func(string) bool { return true }
	if _, e := approvedFile(other, "", yes); e == nil {
		t.Fatal("symlink")
	}
	if e := os.Link(file, other+"2"); e != nil {
		t.Fatal(e)
	}
	if _, e := approvedFile(file, "", yes); e == nil {
		t.Fatal("alias")
	}
	if _, e := approvedFile(dir, "", yes); e == nil {
		t.Fatal("directory")
	}
}
