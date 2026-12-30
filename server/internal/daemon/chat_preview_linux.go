package daemon

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"golang.org/x/sys/unix"
)

func readChatPreview(req protocol.ChatPreview) protocol.ChatPreviewResult {
	deny := protocol.ChatPreviewResult{Status: "denied"}
	if !filepath.IsAbs(req.Directory) || filepath.Clean(req.Directory) != req.Directory || validateLocalPath(req.Directory) != nil {
		return protocol.ChatPreviewResult{Status: "invalid_directory"}
	}
	root, err := unix.Openat2(unix.AT_FDCWD, req.Directory, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return protocol.ChatPreviewResult{Status: "invalid_directory"}
	}
	defer unix.Close(root)
	if req.File == "" {
		return protocol.ChatPreviewResult{Status: "ready"}
	}
	if !fs.ValidPath(req.File) || strings.Contains(req.File, "\\") {
		return deny
	}
	for _, s := range strings.Split(req.File, "/") {
		if strings.HasPrefix(s, ".") {
			return deny
		}
	}
	fd, err := unix.Openat2(root, req.File, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return deny
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Size > 65536 {
		return deny
	}
	f, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return deny
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return deny
	}
	return protocol.ChatPreviewResult{Status: "ready", Text: string(data)}
}
