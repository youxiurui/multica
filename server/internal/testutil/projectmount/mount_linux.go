//go:build linux && agentintegration

// Package projectmount mounts disposable ext4 images in isolated integration tests.
package projectmount

import (
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Mount waits for the foreground driver to finish flushing before checking or
// reusing an image. Returning from unmount alone does not guarantee that.
func Mount(t *testing.T, driver, image, root string) func() {
	t.Helper()
	if os.Getpid() != 1 || os.Getenv("MULTICA_PRIVATE_MOUNT_TEST") != "1" {
		t.Fatal("requires a private PID and mount namespace")
	}
	cmd := exec.Command(driver, "-f", "-o", "nodev,nosuid", image, root)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		var fs unix.Statfs_t
		if unix.Statfs(root, &fs) == nil && fs.Type == unix.FUSE_SUPER_MAGIC {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("driver exited before mount: %v", err)
		case <-deadline.C:
			_ = cmd.Process.Kill()
			<-done
			t.Fatal("driver failed to mount")
		case <-time.After(10 * time.Millisecond):
		}
	}
	closeMount := sync.OnceFunc(func() {
		if err := unix.Unmount(root, 0); err != nil {
			_ = cmd.Process.Kill()
			<-done
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/usr/sbin/e2fsck", "-fn", image).CombinedOutput(); err != nil {
			t.Fatalf("unclean fixture after unmount: %v %s", err, out)
		}
	})
	t.Cleanup(closeMount)
	return closeMount
}
