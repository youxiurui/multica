package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectBubblewrapSelection(t *testing.T) {
	base := filepath.Join(t.TempDir(), "vendor", "platform")
	binary := filepath.Join(base, "bin", "codex")
	bundled := filepath.Join(base, "codex-resources", "bwrap")
	system := filepath.Join(t.TempDir(), "bwrap")
	project := t.TempDir()
	write := func(file string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(root, configured, want string) {
		t.Helper()
		got, err := projectBubblewrap(root, binary, configured, system)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("got %q, %v, want %q", got, err, want)
		}
	}
	write(binary)
	check(project, "", "")
	write(bundled)
	check(project, "", bundled)
	check(base, "", "")
	check(project, "relative", "")
	check(project, system, "")
	if err := os.Chmod(filepath.Dir(bundled), 0777); err != nil {
		t.Fatal(err)
	}
	check(project, "", "")
	write(system)
	check(project, "", system)
	local := filepath.Join(project, "bwrap")
	write(local)
	check(project, local, "")
	alias := filepath.Join(t.TempDir(), "bwrap")
	if err := os.Symlink(local, alias); err != nil {
		t.Fatal(err)
	}
	check(project, alias, "")
	override := filepath.Join(t.TempDir(), "trusted")
	write(override)
	check(project, override, override)
}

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
