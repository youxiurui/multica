//go:build linux && agentintegration

package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil/projectmount"

	"golang.org/x/sys/unix"
)

func TestMountedProjectVisibility(t *testing.T) {
	requireRealAgentSmoke(t)
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" {
		t.Skip("private mount namespace required")
	}
	root, home, other := t.TempDir(), t.TempDir(), t.TempDir()
	if f, err := ProjectMount(root); err == nil {
		f.Close()
		t.Fatal("accepted shared directory")
	}
	identity := ""
	if fuse := os.Getenv("MULTICA_TEST_FUSE2FS"); fuse != "" {
		image := filepath.Join(t.TempDir(), "persistent.img")
		if err := exec.Command("/usr/sbin/mkfs.ext4", "-q", "-F", image, "32M").Run(); err != nil {
			t.Fatal(err)
		}
		projectmount.Mount(t, fuse, image, root)
		dir, err := os.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		identity, err = ProjectMountIdentity(dir)
		dir.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f, e := ProjectMount(root); e == nil {
			f.Close()
			t.Fatal("unsigned volume")
		}
	} else if err := unix.Mount("tmpfs", root, "tmpfs", unix.MS_NODEV|unix.MS_NOSUID, "size=8M"); err != nil {
		t.Fatal(err)
	} else {
		defer unix.Unmount(root, 0)
	}
	// Build tools routinely replace JSON with a shorter document. Verify
	// O_TRUNC on the disposable mount before trusting a filesystem driver.
	path := filepath.Join(root, "diagnostics.json")
	for _, contents := range []string{`{"stage":"building"}`, `{}`, "", `{"ok":true}`} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != contents {
			t.Fatalf("unsafe overwrite on project mount: expected %d bytes, read %d (err=%v)", len(contents), len(got), err)
		}
	}
	alias := t.TempDir()
	if err := unix.Mount(root, alias, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenProjectMount(root, identity); err == nil {
		f.Close()
		t.Error("accepted a second mount of the same volume")
	}
	if err := unix.Unmount(alias, 0); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(other, "fixture")
	if err := os.WriteFile(secret, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(other, "readonly")
	if err := os.WriteFile(bin, []byte("runtime"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := OpenProjectMount(root, identity)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := codexProjectSession{root: root, mount: []*os.File{f}}
	for _, path := range []string{home, bin} {
		file, e := os.Open(path)
		if e != nil {
			t.Fatal(e)
		}
		defer file.Close()
		s.mount = append(s.mount, file)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-ec", `
 test ! -e "$1"
 test ! -e outside
 test "$(cat "$2")" = runtime
 if (echo change > "$2") 2>/dev/null; then exit 1; fi
 if (echo change > outside) 2>/dev/null; then exit 1; fi
 echo ok > inside
 echo ok > "$HOME/private"
 `, "sh", secret, bin)
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if e := s.mountCommand(cmd); e != nil {
		t.Fatal(e)
	}
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v %s", e, out)
	}
	for path, want := range map[string]string{secret: "synthetic", bin: "runtime", filepath.Join(root, "inside"): "ok\n", filepath.Join(home, "private"): "ok\n"} {
		if data, e := os.ReadFile(path); e != nil || string(data) != want {
			t.Fatal("unexpected file state", e)
		}
	}
	// A recovery mount must be unavailable even with its current identity.
	if err := unix.Mount("", root, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_NODEV|unix.MS_NOSUID|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
	current, err := ProjectMountIdentity(f)
	if err != nil {
		t.Fatal(err)
	}
	if m, e := OpenProjectMount(root, current); e == nil {
		m.Close()
		t.Fatal("accepted read-only recovery mount")
	}
}

func TestMountedProjectDevelopment(t *testing.T) {
	requireRealAgentSmoke(t)
	compiler := os.Getenv("MULTICA_TEST_TCC")
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" || compiler == "" {
		t.Skip("requires private mount namespace and fixture compiler")
	}
	root, home := t.TempDir(), t.TempDir()
	if err := unix.Mount("tmpfs", root, "tmpfs", unix.MS_NODEV|unix.MS_NOSUID, "size=8M"); err != nil {
		t.Fatal(err)
	}
	defer unix.Unmount(root, 0)
	f, err := ProjectMount(root)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h, err := os.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	s := codexProjectSession{root: root, home: home, mount: []*os.File{f, h}}
	data, err := os.ReadFile(compiler)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "tcc"), data, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(script string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-ec", script)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		if err := s.mountCommand(cmd); err != nil {
			t.Fatal(err)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run(`git init -q --template= -b main
 mkdir node_modules dep
 echo '#define VALUE 42' > dep/value.h
 echo '#include "node_modules/pkg/value.h"' > main.c
 echo 'int _start(void){return VALUE!=42;}' >> main.c
 git add main.c
 echo '// changed' >> main.c`)
	link := filepath.Join(root, "node_modules", "pkg")
	if err = os.Symlink("../dep", link); err != nil {
		t.Fatal(err)
	}
	if err = s.checkTree(root); err != nil {
		t.Fatal(err)
	}
	run(`test -d .git
 test "$(git status --porcelain -- main.c)" = 'AM main.c'
 test -n "$(git diff -- main.c)"
 ./tcc -nostdlib -c main.c -o main.o
 test -s main.o
 ./tcc -nostdlib -run main.c
 echo '#define VALUE 41' > dep/value.h
 rc=0
 ./tcc -nostdlib -run main.c || rc=$?
 test "$rc" = 1`)
	if err := s.checkTree(root); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"../../outside", "/etc", "missing", "loop"} {
		bad := filepath.Join(root, "node_modules", "loop")
		if err = os.Symlink(target, bad); err != nil {
			t.Fatal(err)
		}
		if s.checkTree(root) == nil {
			t.Fatal("accepted unsafe dependency", target)
		}
		if err = os.Remove(bad); err != nil {
			t.Fatal(err)
		}
	}
}

// Test-only tool mounts keep the production runtime allowlist unchanged.
func TestPersistentDevelopmentTools(t *testing.T) {
	requireRealAgentSmoke(t)
	fuse := os.Getenv("MULTICA_TEST_FUSE2FS")
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" || fuse == "" {
		t.Skip("requires private FUSE namespace")
	}
	root := t.TempDir()
	image := filepath.Join(t.TempDir(), "tools.img")
	if out, e := exec.Command("/usr/sbin/mkfs.ext4", "-q", "-F", image, "256M").CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	for _, script := range []string{
		`git init -q --template= -b main
 mkdir dep
 echo '{"name":"local-dep","version":"1.0.0"}' > dep/package.json
 echo 'module.exports = 42' > dep/index.js
 echo '{"name":"fixture","version":"1.0.0","dependencies":{"local-dep":"link:./dep"},"scripts":{"test":"node test.js"}}' > package.json
 echo 'require("assert").strictEqual(require("local-dep"),42)' > test.js
 echo 'module example.test/demo' > go.mod
 echo 'package main
func main(){println(42)}' > main.go
 echo 'package main
import "testing"
func TestValue(t *testing.T){if 6*7!=42 {t.Fatal()}}' > main_test.go
 git add main.go
 echo '// modified' >> main.go
 node /opt/pnpm/dist/pnpm.cjs install --offline --ignore-scripts
 go build -buildvcs=false -o demo .
 go test -count=1 .`,
		`test -s pnpm-lock.yaml
 test "$(git status --porcelain -- main.go)" = 'AM main.go'
 test -n "$(git diff -- main.go)"
 test "$(./demo 2>&1)" = 42
 node /opt/pnpm/dist/pnpm.cjs install --frozen-lockfile --offline --ignore-scripts
 node /opt/pnpm/dist/pnpm.cjs test
 go test -count=1 .`,
	} {
		func() {
			defer projectmount.Mount(t, fuse, image, root)()
			dir, e := os.Open(root)
			if e != nil {
				t.Fatal(e)
			}
			id, e := ProjectMountIdentity(dir)
			dir.Close()
			if e != nil {
				t.Fatal(e)
			}
			f, e := OpenProjectMount(root, id)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			home := t.TempDir()
			h, e := os.Open(home)
			if e != nil {
				t.Fatal(e)
			}
			defer h.Close()
			s := codexProjectSession{root: root, home: home, mount: []*os.File{f, h}}
			if e := s.checkTree(root); e != nil {
				t.Fatal(e)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-ec", "test ! -e /etc/passwd\n"+script)
			cmd.Dir = root
			cmd.Env = []string{"HOME=" + home, "PATH=/opt/go/bin:/usr/bin:/bin", "CGO_ENABLED=0", "GOPROXY=off", "GOTOOLCHAIN=local", "GOMAXPROCS=2", "DO_NOT_TRACK=1", "NEXT_TELEMETRY_DISABLED=1", "npm_config_offline=true"}
			if e := s.mountCommand(cmd); e != nil {
				t.Fatal(e)
			}
			var binds []string
			for src, dst := range map[string]string{os.Getenv("MULTICA_TEST_GO"): "/opt/go", os.Getenv("MULTICA_TEST_NODE"): "/usr/bin/node", os.Getenv("MULTICA_TEST_PNPM"): "/opt/pnpm"} {
				if !filepath.IsAbs(src) || src == "/" {
					t.Fatal("missing tool root")
				}
				binds = append(binds, "--ro-bind", src, dst)
			}
			for _, lib := range []string{"libstdc++.so.6", "libdl.so.2", "libpthread.so.0"} {
				path := "/lib/x86_64-linux-gnu/" + lib
				binds = append(binds, "--ro-bind", path, path)
			}
			cmd.Args = append(cmd.Args[:1], append(binds, cmd.Args[1:]...)...)
			out, e := cmd.CombinedOutput()
			t.Log(string(out))
			if e != nil {
				t.Fatal(e)
			}
		}()
	}
}

func TestRejectUnsafeToolBundle(t *testing.T) {
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" {
		t.Skip("requires private mount namespace")
	}
	if err := unix.Mount("tmpfs", "/mnt", "tmpfs", unix.MS_NODEV|unix.MS_NOSUID, "mode=755,size=1M"); err != nil {
		t.Fatal(err)
	}
	defer unix.Unmount("/mnt", 0)
	const base = "/mnt/multica-tools/"
	for _, dir := range []string{"go/bin", "pnpm/dist", "pnpm/bin"} {
		if err := os.MkdirAll(base+dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"go/bin/go", "pnpm/dist/pnpm.cjs", "pnpm/bin/pnpm.cjs", "node", "bwrap"} {
		if err := os.WriteFile(base+path, []byte("fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := projectToolArgs("go-node-v1"); err == nil {
		t.Fatal("writable bundle accepted")
	}
	if err := unix.Mount("", "/mnt", "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := projectToolArgs("go-node-v1"); err != nil {
		t.Fatalf("valid read-only bundle: %v", err)
	}
	if err := unix.Mount("", "/mnt", "", unix.MS_REMOUNT|unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(base+"node", base+"replacement"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("replacement", base+"node"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("", "/mnt", "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := projectToolArgs("go-node-v1"); err == nil {
		t.Fatal("symlink accepted")
	}
}
