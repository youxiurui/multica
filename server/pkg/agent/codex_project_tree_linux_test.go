package agent

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestProjectTree(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(t.TempDir(), "fixture")
	if err := os.WriteFile(src, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkProjectTree(root); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		target := filepath.Join(root, "alias")
		if err := link(src, target); err != nil {
			t.Fatal(err)
		}
		if checkProjectTree(root) == nil {
			t.Fatal("linked file accepted")
		}
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProjectTreeInPlaceMasksOnlyLinkedInstall(t *testing.T) {
	root := t.TempDir()
	deps := filepath.Join(root, "node_modules", ".pnpm", "pkg")
	if err := os.MkdirAll(deps, 0700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(store, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	s := &codexProjectSession{root: root, mount: []*os.File{dir}, inPlace: true}
	if err := s.checkTree(root); err != nil || s.maskNodeModules {
		t.Fatal("ordinary install should remain visible", err)
	}
	if err := os.Link(store, filepath.Join(deps, "index.js")); err != nil {
		t.Fatal(err)
	}
	if err := s.checkTree(root); err != nil || !s.maskNodeModules {
		t.Fatal("shared package store must be hidden", err)
	}
	s.inPlace = false
	if s.checkTree(root) == nil {
		t.Fatal("signed mount accepted a hard link")
	}
	s.inPlace = true
	if err := os.Link(store, filepath.Join(root, "node_modules-other")); err != nil {
		t.Fatal(err)
	}
	if s.checkTree(root) == nil {
		t.Fatal("accepted a hard link outside the masked directory")
	}
}

func TestDependencyLookupRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		transient int
		final     error
		calls     int
	}{
		{"success", 0, nil, 1}, {"last attempt", 7, nil, 8}, {"exhausted", 8, unix.EAGAIN, 8}, {"escape", 1, unix.EXDEV, 2}, {"symlink loop", 0, unix.ELOOP, 1}, {"denied", 0, unix.EACCES, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fd, err := openDependency(42, "node_modules/pkg", func(dir int, path string, how *unix.OpenHow) (int, error) {
				calls++
				if dir != 42 || path != "node_modules/pkg" || how.Flags != unix.O_PATH|unix.O_CLOEXEC || how.Resolve != unix.RESOLVE_BENEATH|unix.RESOLVE_NO_MAGICLINKS|unix.RESOLVE_NO_XDEV {
					t.Fatal("lookup constraints changed")
				}
				if calls <= tc.transient {
					return -1, unix.EAGAIN
				}
				if tc.final != nil {
					return -1, tc.final
				}
				return 17, nil
			})
			if calls != tc.calls || err != tc.final || (err == nil) != (fd == 17) {
				t.Fatalf("fd %d, err %v after %d attempts", fd, err, calls)
			}
		})
	}
}

func TestProjectToolCacheScope(t *testing.T) {
	for _, tc := range []struct {
		profile       string
		mounted, want bool
	}{
		{"", true, false}, {"go-node-v1", false, false}, {"go-node-v1", true, true},
	} {
		s := &codexProjectSession{toolProfile: tc.profile}
		if tc.mounted {
			s.mount = []*os.File{}
		}
		c := codexClient{projectSession: s}
		c.cfg.CodexProjectRoot = t.TempDir()
		c.cfg.CodexInteraction = func(protocol.TaskInteraction) protocol.TaskDecision { return protocol.TaskDecision{} }
		cfg := map[string]any{}
		c.configureInteraction(map[string]any{"config": cfg})
		perms := cfg["permissions"].(map[string]any)["multica-project"].(map[string]any)
		fs := perms["filesystem"].(map[string]string)
		_, set := cfg["shell_environment_policy"]
		if (fs[projectToolCache] == "write") != tc.want || set != tc.want || fs["/tmp"] != "" || fs["/run"] != "" {
			t.Fatalf("cache scope: %+v", tc)
		}
	}
}
