//go:build offlinesandbox

package processtree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestOfflineJob(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("requires unprivileged test user")
	}
	if _, err := os.Stat("/usr/bin/setpriv"); err != nil {
		t.Skip("setpriv unavailable")
	}
	base := t.TempDir()
	project := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(project, 0700))
	must(os.WriteFile(outside, []byte("original\n"), 0600))
	must(os.Symlink(outside, filepath.Join(project, "alias")))
	must(os.WriteFile(filepath.Join(project, "script"), []byte(`
echo local > result || exit 1
if read value < ../outside; then exit 2; fi
if read value < alias; then exit 3; fi
if (echo bad > alias); then exit 4; fi
test -z "$MCP_TOKEN" || exit 5
echo isolated
`), 0600))
	t.Setenv("MCP_TOKEN", "fixture")
	job := OfflineJob{Directory: project, Executable: "/usr/bin/dash"}
	run := func(script, expected string) {
		t.Helper()
		job.Args = []string{"-c", script}
		var b bytes.Buffer
		err := job.Run(t.Context(), &b)
		if err != nil || !strings.Contains(b.String(), expected) {
			t.Fatalf("%v output %s", err, b.String())
		}
	}
	run("/usr/bin/dash script", "isolated")
	job.ReadFiles = []string{outside}
	run(`read value < ../outside && echo "$value"; if (echo bad > ../outside); then exit 1; fi`, "original")
	job.ReadFiles = nil
	job.WriteFiles = []string{outside}
	run(`if read v < ../outside; then exit 1; fi; echo granted > ../outside`, "")
	data, err := os.ReadFile(outside)
	must(err)
	if string(data) != "granted\n" {
		t.Fatal("write grant failed")
	}
	job.WriteFiles = nil
	run("/usr/bin/dash script", "isolated")
	job.ReadFiles = []string{filepath.Join(project, "alias")}
	if err := job.Run(t.Context(), nil); !errors.Is(err, unix.ELOOP) {
		t.Fatalf("link grant: %v", err)
	}
	hard := filepath.Join(base, "hard")
	must(os.Link(outside, hard))
	job.ReadFiles = []string{hard}
	if err := job.Run(t.Context(), nil); err == nil {
		t.Fatal("hard link grant accepted")
	}
	must(os.Remove(hard))
	job.ReadFiles = nil
	job.WriteFiles = []string{outside}
	job.Args = []string{"-c", `(exec 8>> ../outside; echo ready; while :; do :; done) < result & wait`}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, w, err := os.Pipe()
	must(err)
	defer r.Close()
	done := make(chan error, 1)
	go func() { done <- job.Run(ctx, w); w.Close() }()
	must(r.SetReadDeadline(time.Now().Add(8 * time.Second)))
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			cancel()
			t.Fatalf("child readiness: %v, job: %v", err, <-done)
		}

		if line == "ready\n" {
			break
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("revocation %v", err)
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("descendant still holds output: %v", err)
	}
}

func TestOfflineMCP(t *testing.T) {
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "fake-agent" {
		if os.Getpid() != 1 {
			t.Fatal("missing PID namespace")
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestOfflineMCP$", "-test.v", "--", "fake-stdio-mcp")
		cmd.Stdin = strings.NewReader("read outside\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "request refused") {
			t.Fatalf("MCP helper %v %s", err, out)
		}
		t.Log("MCP child isolated")
		return
	}
	if len(os.Args) > 1 && os.Args[len(os.Args)-1] == "fake-stdio-mcp" {
		if msg, err := io.ReadAll(os.Stdin); err != nil || string(msg) != "read outside\n" {
			t.Fatal("missing mock request")
		}
		if err := os.Chmod("../outside", 0644); !errors.Is(err, unix.EPERM) {
			t.Fatalf("chmod: %v", err)
		}
		for _, family := range []int{unix.AF_UNIX, unix.AF_INET, unix.AF_INET6} {
			fd, err := unix.Socket(family, unix.SOCK_STREAM, 0)
			if err == nil {
				unix.Close(fd)
			}
			if !errors.Is(err, unix.EPERM) {
				t.Fatalf("socket family %d: %v", family, err)
			}
		}
		if _, err := os.ReadFile("../outside"); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("file access: %v", err)
		}
		t.Log("request refused")
		return
	}
	if os.Getuid() == 0 {
		t.Skip("requires unprivileged test user")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "outside"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	job := OfflineJob{Directory: dir, Executable: exe, Args: []string{"-test.run=^TestOfflineMCP$", "-test.v", "--", "fake-agent"}}
	if err := job.Run(t.Context(), &output); err != nil || !strings.Contains(output.String(), "MCP child isolated") {
		t.Fatalf("%v: %s", err, output.String())
	}
}
