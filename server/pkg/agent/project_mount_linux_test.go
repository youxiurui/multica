package agent

import (
	"os"
	"testing"
)

func TestSharedProjectDirectoryRejected(t *testing.T) {
	root := t.TempDir()
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	ids := []string{""}
	if id, e := ProjectMountIdentity(dir); e == nil {
		ids = append(ids, id)
	}
	for _, id := range ids {
		if f, e := OpenProjectMount(root, id); e == nil {
			f.Close()
			t.Fatal("accepted a subdirectory of a shared mount")
		}
	}
}

func TestProjectToolProfile(t *testing.T) {
	args, err := projectToolArgs("")
	if err != nil || len(args) != 2 || args[0] != "--tmpfs" || args[1] != "/tmp" {
		t.Fatal("default profile changed")
	}
	for _, profile := range []string{"1", "go-node-v2", "/tmp/tools", "go-node-v1 "} {
		if _, err := projectToolArgs(profile); err == nil {
			t.Fatalf("accepted %q", profile)
		}
	}
}

func TestProjectDirectoryInPlace(t *testing.T) {
	root := t.TempDir()
	f, err := openProjectDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	link := t.TempDir() + "/alias"
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{link, "/", "/proc", "/tmp", root + "/.."} {
		if f, e := openProjectDirectory(invalid); e == nil {
			f.Close()
			t.Fatalf("accepted %s", invalid)
		}
	}
}
