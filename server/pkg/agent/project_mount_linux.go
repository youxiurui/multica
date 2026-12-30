package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Require the root of a dedicated filesystem, never a directory on a shared
// volume. The mount table must be managed outside the execution process.
func ProjectMount(root string) (*os.File, error) { return OpenProjectMount(root, "") }

// The administrator signs this boot-specific mount ID after verifying the
// backing image. A remount requires reauthorization even at the same path.
func ProjectMountIdentity(f *os.File) (string, error) {
	var st unix.Statx_t
	if unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID_UNIQUE, &st) != nil || st.Mask&unix.STATX_MNT_ID_UNIQUE == 0 {
		return "", errMount
	}
	boot, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil || len(strings.TrimSpace(string(boot))) != 36 {
		return "", errMount
	}
	return fmt.Sprintf("%s:%d", strings.TrimSpace(string(boot)), st.Mnt_id), nil
}

// Pin a directory on the owner's existing filesystem for --bind-fd.
// Never recursively expose nested mounts inside the working tree.
func openProjectDirectory(root string) (*os.File, error) {
	if runtime.GOARCH != "amd64" || !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || strings.ContainsAny(root, " \t\n\\") {
		return nil, errMount
	}
	for _, reserved := range []string{"/proc", "/sys", "/dev", "/run", "/bin", "/lib", "/lib64", "/usr", "/etc"} {
		if root == reserved || strings.HasPrefix(root, reserved+"/") {
			return nil, errMount
		}
	}
	if root == "/tmp" {
		return nil, errMount
	}
	fd, e := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if e != nil {
		return nil, errMount
	}
	f := os.NewFile(uintptr(fd), root)
	var fs unix.Statfs_t
	if unix.Fstatfs(fd, &fs) != nil || fs.Flags&unix.ST_RDONLY != 0 {
		f.Close()
		return nil, errMount
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	if e != nil {
		f.Close()
		return nil, errMount
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && strings.HasPrefix(fields[4], root+"/") {
			f.Close()
			return nil, errMount
		}
	}
	return f, nil
}

func OpenProjectMount(root, identity string) (*os.File, error) {
	f, err := openProjectDirectory(root)
	if err != nil {
		return nil, err
	}
	fd := int(f.Fd())
	var fs unix.Statfs_t
	var st unix.Stat_t
	const flags = unix.ST_NODEV | unix.ST_NOSUID
	if unix.Fstatfs(fd, &fs) != nil || fs.Flags&flags != flags || fs.Flags&unix.ST_RDONLY != 0 || unix.Fstat(fd, &st) != nil {
		f.Close()
		return nil, errMount
	}
	// Modern fuse2fs exposes the ext4 root inode. Reject legacy synthetic
	// roots, including the driver that fails to truncate on O_TRUNC.
	rootInode := uint64(1)
	kind := "tmpfs"
	if identity != "" {
		got, err := ProjectMountIdentity(f)
		if err != nil || got != identity || (fs.Type != unix.FUSE_SUPER_MAGIC && fs.Type != unix.TMPFS_MAGIC) {
			f.Close()
			return nil, errMount
		}
		if fs.Type == unix.FUSE_SUPER_MAGIC {
			kind = "fuse.ext4"
			rootInode = 2
		}
	} else if fs.Type != unix.TMPFS_MAGIC {
		f.Close()
		return nil, errMount
	}
	if st.Ino != rootInode {
		f.Close()
		return nil, errMount
	}
	raw, e := os.ReadFile("/proc/self/mountinfo")
	dev := fmt.Sprintf("%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev))
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		if (fields[2] == dev && fields[4] != root) || strings.HasPrefix(fields[4], root+"/") {
			f.Close()
			return nil, errMount
		}
		if fields[4] == root {
			if found || !strings.Contains(line, " - "+kind+" ") || fields[2] != dev || fields[3] != "/" {
				f.Close()
				return nil, errMount
			}
			found = true
		}
	}
	if e != nil || !found {
		f.Close()
		return nil, errMount
	}
	return f, nil
}

var errProjectBubblewrap = errors.New("project chat requires a trusted Bubblewrap executable on the original device")

// Only look beside the already resolved native Codex executable. Neither
// PATH nor a project-local installation may supply the outer sandbox.
func projectBubblewrap(root, binary, configured, system string) (string, error) {
	path := configured
	if path == "" {
		path = system
		if _, err := os.Lstat(system); os.IsNotExist(err) {
			bin := filepath.Dir(binary)
			base := filepath.Dir(bin)
			if !filepath.IsAbs(binary) || filepath.Base(binary) != "codex" || filepath.Base(bin) != "bin" || filepath.Base(filepath.Dir(base)) != "vendor" {
				return "", errProjectBubblewrap
			}
			resources := filepath.Join(base, "codex-resources")
			path = filepath.Join(resources, "bwrap")
			// Trust the same installation as the selected native executable.
			// Refuse writable package directories or a substituted resource.
			for _, p := range []string{base, bin, binary, resources, path} {
				var st unix.Stat_t
				if unix.Lstat(p, &st) != nil || st.Mode&0022 != 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
					return "", errProjectBubblewrap
				}
				if p == binary || p == path {
					if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
						return "", errProjectBubblewrap
					}
				} else if st.Mode&unix.S_IFMT != unix.S_IFDIR {
					return "", errProjectBubblewrap
				}
			}
		}
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errProjectBubblewrap
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path || real == root || strings.HasPrefix(real, root+"/") {
		return "", errProjectBubblewrap
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || unix.Access(path, unix.X_OK) != nil {
		return "", errProjectBubblewrap
	}
	return path, nil
}

func (s *codexProjectSession) mountCommand(cmd *exec.Cmd) error {
	if len(cmd.ExtraFiles) != 0 || len(cmd.Env) == 0 || cmd.Dir != s.root || s.mount == nil {
		return errMount
	}
	bwrap, err := projectBubblewrap(s.root, s.binary, os.Getenv("MULTICA_PROJECT_BWRAP"), "/usr/bin/bwrap")
	if err != nil {
		return err
	}
	args := []string{bwrap, "--die-with-parent", "--new-session", "--unshare-user", "--uid", "65534", "--gid", "65534", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--cap-drop", "ALL", "--proc", "/proc", "--dev", "/dev"}
	tools, err := projectToolArgs(s.toolProfile)
	if err != nil {
		return err
	}
	args = append(args, tools...)
	if s.toolProfile == "" {
		args = append(args, "--ro-bind", bwrap, "/usr/bin/bwrap")
	}
	// Expose the local Git executable without host templates, config or helpers.
	if _, err := os.Stat("/usr/bin/git"); err == nil {
		args = append(args, "--ro-bind", "/usr/bin/git", "/usr/bin/git",
			"--ro-bind", "/usr/lib/x86_64-linux-gnu/libz.so.1", "/lib/x86_64-linux-gnu/libz.so.1")
	}
	for _, name := range []string{"dash", "bash", "env", "cat", "ls", "mkdir", "touch", "printf", "pwd", "true", "false"} {
		path := "/usr/bin/" + name
		args = append(args, "--ro-bind", path, path)
	}
	args = append(args, "--symlink", "usr/bin", "/bin", "--symlink", "dash", "/usr/bin/sh")
	for _, name := range []string{"libcap.so.2", "libc.so.6", "libm.so.6", "libgcc_s.so.1", "libtinfo.so.6", "libselinux.so.1", "libpcre2-8.so.0"} {
		args = append(args, "--ro-bind", "/usr/lib/x86_64-linux-gnu/"+name, "/lib/x86_64-linux-gnu/"+name)
	}
	args = append(args, "--ro-bind", "/lib64/ld-linux-x86-64.so.2", "/lib64/ld-linux-x86-64.so.2")
	for i, file := range s.mount {
		flag := "--bind-fd"
		if i == 2 {
			flag = "--ro-bind-fd"
		}
		args = append(args, flag, strconv.Itoa(3+i), file.Name())
		cmd.ExtraFiles = append(cmd.ExtraFiles, file)
	}
	if s.maskNodeModules {
		deps := filepath.Join(s.root, "node_modules")
		if info, err := os.Lstat(deps); err != nil || !info.IsDir() {
			return errMount
		}
		args = append(args, "--tmpfs", deps, "--remount-ro", deps)
	}
	args = append(args, "--remount-ro", "/", "--chdir", s.root, "--")
	if s.home != "" {
		cmd.Env = append(cmd.Env, "TMPDIR="+s.home)
	}
	cmd.Args = append(args, cmd.Args...)
	cmd.Path = bwrap
	return nil
}

// Only the daemon operator selects this profile. The bundle must be a
// dedicated, immutable administrator-provisioned tree, never a task path.
func projectToolArgs(profile string) ([]string, error) {
	if profile == "" {
		return []string{"--tmpfs", "/tmp"}, nil
	}
	if profile != "go-node-v1" {
		return nil, errMount
	}
	const base = "/mnt/multica-tools"
	for _, path := range []string{"/mnt", base, base + "/go", base + "/pnpm", base + "/node", base + "/bwrap", base + "/go/bin/go", base + "/pnpm/dist/pnpm.cjs", base + "/pnpm/bin/pnpm.cjs"} {
		var st unix.Stat_t
		real, e := filepath.EvalSymlinks(path)
		if e != nil || real != path || unix.Stat(path, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return nil, errMount
		}
		if path == "/mnt" {
			continue
		}
		var fs unix.Statfs_t
		if unix.Statfs(path, &fs) != nil || fs.Flags&unix.ST_RDONLY == 0 {
			return nil, errMount
		}
		switch path {
		case base, base + "/go", base + "/pnpm":
			if st.Mode&unix.S_IFMT != unix.S_IFDIR {
				return nil, errMount
			}
		default:
			if st.Mode&unix.S_IFMT != unix.S_IFREG || (path != base+"/pnpm/dist/pnpm.cjs" && st.Mode&0111 == 0) {
				return nil, errMount
			}
		}
	}
	args := []string{"--tmpfs", "/tmp", "--perms", "0700", "--size", strconv.FormatInt(3<<30, 10), "--tmpfs", projectToolCache, "--ro-bind", base + "/go", "/usr/local/go", "--ro-bind", base + "/pnpm", "/usr/local/pnpm", "--ro-bind", base + "/node", "/usr/bin/node", "--ro-bind", base + "/bwrap", "/usr/bin/bwrap"}
	// Nested package scripts invoke pnpm by name. Its generated .bin shims
	// use these three utilities to locate the package entry point.
	args = append(args, "--symlink", "/usr/local/pnpm/bin/pnpm.cjs", "/usr/bin/pnpm")
	for _, name := range []string{"dirname", "sed", "uname"} {
		path := "/usr/bin/" + name
		args = append(args, "--ro-bind", path, path)
	}
	for _, lib := range []string{"libacl.so.1", "libdl.so.2", "libpthread.so.0", "librt.so.1", "libstdc++.so.6"} {
		args = append(args, "--ro-bind", "/usr/lib/x86_64-linux-gnu/"+lib, "/lib/x86_64-linux-gnu/"+lib)
	}
	return args, nil
}
