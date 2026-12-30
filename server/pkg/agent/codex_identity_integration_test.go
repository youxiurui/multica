//go:build agentintegration && linux

package agent

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// Use a separate synthetic parent: changing the test runner's environment
// after exec would not exercise the initial environment visible in procfs.
func TestProjectIdentity(t *testing.T) {
	requireRealAgentSmoke(t)
	const stage = "MULTICA_IDENTITY_FIXTURE"
	switch os.Getenv(stage) {
	case "":
		cmd := exec.CommandContext(t.Context(), "/usr/bin/unshare", "-Urm", "--propagation", "private", os.Args[0], "-test.run=^TestProjectIdentity$")
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), stage + "=parent", "MULTICA_RUN_REAL_AGENT_SMOKE=1", "OPENAI_API_KEY=" + rand.Text()}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("parent: %v %s", err, out)
		}
	case "parent":
		root := t.TempDir()
		if err := unix.Mount("tmpfs", root, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=8M"); err != nil {
			t.Fatal(err)
		}
		defer unix.Unmount(root, 0)
		marker := os.Getenv("OPENAI_API_KEY")
		initial, err := os.ReadFile("/proc/self/environ")
		if err != nil || marker == "" || !bytes.Contains(initial, []byte(marker)) {
			t.Fatal("missing synthetic parent marker")
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestProjectIdentity$")
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "MULTICA_RUN_REAL_AGENT_SMOKE=1", fmt.Sprintf("%s=%d", stage, os.Getpid())}
		if err := (&codexProjectSession{}).connectModel(t.Context(), cmd); err != nil {
			t.Fatal(err)
		}
		// The test binary only needs its own arguments, not Codex provider options.
		cmd.Args = cmd.Args[:2]
		if err := isolateProjectProcess(cmd); err != nil {
			t.Fatal(err)
		}
		if out, err := cmd.CombinedOutput(); err != nil || bytes.Contains(out, []byte(marker)) {
			t.Fatalf("child failed or leaked marker: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "checked")); err != nil {
			t.Fatal("child did not finish")
		}
	default:
		if os.Getpid() != 1 || os.Getppid() != 0 || os.Getuid() != 65534 || os.Getgid() != 65534 {
			t.Fatal("unexpected process identity")
		}
		if _, ok := os.LookupEnv("OPENAI_API_KEY"); ok || os.Getenv("MULTICA_MODEL_SESSION") == "" {
			t.Fatal("invalid credentials")
		}
		for _, name := range []string{"environ", "mem", "fd", "root"} {
			if _, err := os.Stat(filepath.Join("/proc", os.Getenv(stage), name)); !os.IsNotExist(err) {
				t.Fatal("parent visible")
			}
		}
		status, err := os.ReadFile("/proc/self/status")
		if err != nil || !strings.Contains(string(status), "NoNewPrivs:\t1") || !strings.Contains(string(status), "CapEff:\t0000000000000000") {
			t.Fatal("privileges retained")
		}
		if err := os.WriteFile("checked", nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
