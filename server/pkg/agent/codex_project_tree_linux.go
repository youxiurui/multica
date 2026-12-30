package agent

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Reject known aliases before launch. This is a preflight only: a mutable
// tree still requires an independently enforced runtime boundary.
func checkProjectTree(root string) error {
	return (&codexProjectSession{}).checkTree(root)
}

func (s *codexProjectSession) checkTree(root string) error {
	var device uint64
	deps := filepath.Join(root, "node_modules") + "/"
	s.maskNodeModules = false
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if s.maskNodeModules && strings.HasPrefix(path, deps) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("project metadata unavailable")
		}
		if path == root {
			device = uint64(st.Dev)
		}
		// pnpm can hard-link packages to a store outside the project.
		// Hide the entire install in the mount namespace before execution.
		if s.inPlace && root == s.root && len(s.mount) > 0 && uint64(st.Dev) == device &&
			info.Mode().IsRegular() && st.Nlink > 1 && strings.HasPrefix(path, deps) {
			s.maskNodeModules = true
			return nil
		}
		// Only a pinned volume can admit package-manager links. Resolve
		// the complete chain beneath the volume without following magic links.
		if info.Mode()&fs.ModeSymlink != 0 && len(s.mount) > 0 && root == s.root {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			if strings.Contains("/"+rel, "/node_modules/") && !strings.Contains("/"+rel, "/.git/") {
				fd, err := openDependency(int(s.mount[0].Fd()), rel, unix.Openat2)
				if err != nil {
					return errors.New("dependency link cannot be resolved inside project")
				}
				return unix.Close(fd)
			}
		}
		if uint64(st.Dev) != device || (!info.IsDir() && (!info.Mode().IsRegular() || st.Nlink != 1)) {
			return errors.New("project contains linked, mounted or special files")
		}
		return nil
	})
}

// RESOLVE_BENEATH may report EAGAIN during concurrent renames. Retry
// only inconclusive lookups with the same pinned root and restrictions.
func openDependency(dir int, rel string, open func(int, string, *unix.OpenHow) (int, error)) (int, error) {
	how := unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV}
	for range 8 {
		fd, err := open(dir, rel, &how)
		if err != unix.EAGAIN {
			return fd, err
		}
	}
	return -1, unix.EAGAIN
}
