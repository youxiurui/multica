package daemon

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/projectpermit"
	"golang.org/x/sys/unix"
)

// Hold a metadata-only reference during approval. Reopen that inode with
// only the requested rights, never the potentially substituted pathname.
func approvedFile(path, text string, approve func(string) bool) (string, error) {
	denied := projectpermit.ErrDenied
	for _, prefix := range []string{"/proc/", "/sys/", "/dev/", "/run/"} {
		if strings.HasPrefix(path, prefix) {
			return "", denied
		}
	}
	how := &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS}
	fd, err := unix.Openat2(unix.AT_FDCWD, path, how)
	if err != nil {
		return "", denied
	}
	defer unix.Close(fd)
	var orig unix.Stat_t
	if unix.Fstat(fd, &orig) != nil || orig.Mode&unix.S_IFMT != unix.S_IFREG || orig.Nlink != 1 {
		return "", denied
	}
	identity := ""
	var stx unix.Statx_t
	if unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BTIME, &stx) == nil && stx.Mask&unix.STATX_BTIME != 0 {
		identity = fmt.Sprintf("%d:%d:%d:%d", orig.Dev, orig.Ino, stx.Btime.Sec, stx.Btime.Nsec)
	}
	if !approve(identity) {
		return "", denied
	}
	same := func() bool {
		now, e := unix.Openat2(unix.AT_FDCWD, path, how)
		if e != nil {
			return false
		}
		defer unix.Close(now)
		var st unix.Stat_t
		return unix.Fstat(now, &st) == nil && st.Dev == orig.Dev && st.Ino == orig.Ino && st.Nlink == 1 && st.Ctim == orig.Ctim
	}
	if !same() {
		return "", denied
	}
	mode := os.O_RDONLY
	if text != "" {
		mode = os.O_WRONLY | os.O_APPEND
	}
	f, e := os.OpenFile(fmt.Sprintf("/proc/self/fd/%d", fd), mode, 0)
	if e != nil {
		return "", denied
	}
	defer f.Close()
	if !same() {
		return "", denied
	}
	if text != "" {
		if _, e = f.WriteString(text); e != nil {
			return "", denied
		}
		return "Appended", nil
	}
	const limit = 64 << 10
	data, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || len(data) > limit || !utf8.Valid(data) || !same() {
		return "", denied
	}
	return string(data), nil
}
