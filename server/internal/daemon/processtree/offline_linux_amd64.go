//go:build offlinesandbox

package processtree

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// OfflineJob runs a trusted, dynamically linked helper with a fresh ruleset.
// This experimental profile is for offline tests only. It cannot authorize
// agent execution: Landlock does not hide metadata or pre-existing hard links.
type OfflineJob struct {
	Directory, Executable string
	Args                  []string
	ReadFiles, WriteFiles []string
}

// Run pins each rule before launch. Cancel the context and wait for Run to
// return before acknowledging revocation. A new job needs fresh grants.
func (job OfflineJob) Run(ctx context.Context, output io.Writer) error {
	if os.Getuid() == 0 {
		return errors.New("offline job requires an unprivileged user")
	}
	args := []string{"--no-new-privs", "--bounding-set=-all", "--landlock-access", "fs", "--seccomp-filter", "/proc/self/fd/3"}
	filter, err := offlineFilter()
	if err != nil {
		return err
	}
	files := []*os.File{filter}
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	pin := func(path, rights string, dir bool) error {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
			return errors.New("invalid offline path")
		}
		fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
		if err != nil {
			return err
		}
		files = append(files, os.NewFile(uintptr(fd), path))
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return err
		}
		if (dir && st.Mode&unix.S_IFMT != unix.S_IFDIR) || (!dir && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1)) {
			return errors.New("unexpected offline grant target")
		}
		args = append(args, "--landlock-rule", fmt.Sprintf("path-beneath:%s:/proc/self/fd/%d", rights, len(files)+2))
		return nil
	}
	if err := pin(job.Directory, "read-file,read-dir,write-file,truncate,make-reg,make-dir,remove-file,remove-dir", true); err != nil {
		return err
	}
	if err := pin(job.Executable, "execute,read-file", false); err != nil {
		return err
	}
	for _, path := range job.ReadFiles {
		if err := pin(path, "read-file", false); err != nil {
			return err
		}
	}
	for _, path := range job.WriteFiles {
		if err := pin(path, "write-file,truncate", false); err != nil {
			return err
		}
	}
	for _, lib := range []string{"/lib64/ld-linux-x86-64.so.2", "/lib/x86_64-linux-gnu/libc.so.6"} {
		args = append(args, "--landlock-rule", "path-beneath:execute,read-file:"+lib)
	}
	args = append(args, "--landlock-rule", "path-beneath:read-file:/dev/null")
	args = append(args, "--", job.Executable)
	cmd := exec.Command("/usr/bin/setpriv", append(args, job.Args...)...)
	cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", files[1].Fd())
	cmd.Env = []string{"LANG=C", "PWD=" + job.Directory}
	cmd.ExtraFiles = files
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET | unix.CLONE_NEWIPC | unix.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	// PID 1 exits on SIGKILL, which tears down every descendant in its namespace.
	return Run(ctx, cmd, 2*time.Second)
}

// A network namespace alone still allows pathname Unix sockets. Deny socket
// creation and asynchronous I/O, including alternate syscall ABIs.
func offlineFilter() (*os.File, error) {
	ins := []bpf.Instruction{
		bpf.LoadAbsolute{Off: 4, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.AUDIT_ARCH_X86_64, SkipTrue: 1},
		bpf.RetConstant{Val: unix.SECCOMP_RET_KILL_PROCESS},
		bpf.LoadAbsolute{Off: 0, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpGreaterOrEqual, Val: 1 << 30, SkipFalse: 1},
		bpf.RetConstant{Val: unix.SECCOMP_RET_KILL_PROCESS},
	}
	for _, nr := range []uint32{unix.SYS_SOCKET, unix.SYS_CONNECT, unix.SYS_IO_URING_SETUP, unix.SYS_SETNS, unix.SYS_UNSHARE,
		unix.SYS_CHMOD, unix.SYS_FCHMOD, unix.SYS_FCHMODAT, unix.SYS_FCHMODAT2,
		unix.SYS_CHOWN, unix.SYS_LCHOWN, unix.SYS_FCHOWN, unix.SYS_FCHOWNAT,
		unix.SYS_SETXATTR, unix.SYS_LSETXATTR, unix.SYS_FSETXATTR,
		unix.SYS_REMOVEXATTR, unix.SYS_LREMOVEXATTR, unix.SYS_FREMOVEXATTR,
		unix.SYS_UTIME, unix.SYS_UTIMES, unix.SYS_FUTIMESAT, unix.SYS_UTIMENSAT,
	} {
		ins = append(ins, bpf.JumpIf{Cond: bpf.JumpEqual, Val: nr, SkipFalse: 1}, bpf.RetConstant{Val: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)})
	}
	raw, err := bpf.Assemble(append(ins, bpf.RetConstant{Val: unix.SECCOMP_RET_ALLOW}))
	if err != nil {
		return nil, err
	}
	fd, err := unix.MemfdCreate("offline-filter", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "offline-filter")
	if err := binary.Write(f, binary.LittleEndian, raw); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
