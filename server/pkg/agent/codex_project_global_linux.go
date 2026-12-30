package agent

import (
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

const systemProviderConfig = "/etc/multica/codex/config.toml"

// Resolve the account through the OS, independently of HOME, CODEX_HOME,
// the working directory and any per-task configuration layers.
func globalResponsesEndpoint(path string) (string, error) {
	owner := 0
	if path != systemProviderConfig {
		owner = os.Geteuid()
		account, err := user.LookupId(strconv.Itoa(owner))
		if err != nil || !filepath.IsAbs(account.HomeDir) || path != filepath.Join(account.HomeDir, ".codex", "config.toml") {
			return "", errProjectModel
		}
	}
	return readGlobalProvider("/", path, owner)
}

// Open each component relative to its verified parent. Never reopen the
// pathname after checking it or follow links to other configuration files.
func readGlobalProvider(root, path string, owner int) (string, error) {
	dir, err := os.Open(root)
	if err != nil {
		return "", errProjectModel
	}
	defer func() { dir.Close() }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, name := range parts {
		if name == "" || name == "." || name == ".." {
			return "", errProjectModel
		}
		last := i == len(parts)-1
		flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_RDONLY
		if !last {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
		if err != nil {
			return "", errProjectModel
		}
		dir.Close()
		dir = os.NewFile(uintptr(fd), name)
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || (st.Uid != 0 && int(st.Uid) != owner) || st.Mode&0022 != 0 {
			return "", errProjectModel
		}
		if last && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1) {
			return "", errProjectModel
		}
	}
	const maxSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(dir, maxSize+1))
	if err != nil || len(data) > maxSize {
		return "", errProjectModel
	}
	// Decode only routing fields. Provider authentication and custom headers
	// are never imported or evaluated by the daemon.
	var cfg struct {
		Active    string `toml:"model_provider"`
		Providers map[string]struct {
			Base   string `toml:"base_url"`
			Wire   string `toml:"wire_api"`
			OpenAI bool   `toml:"requires_openai_auth"`
		} `toml:"model_providers"`
	}
	if toml.Unmarshal(data, &cfg) != nil || cfg.Active == "" {
		return "", errProjectModel
	}
	p, ok := cfg.Providers[cfg.Active]
	if !ok || p.Wire != "responses" || p.OpenAI || p.Base == "" {
		return "", errProjectModel
	}
	return strings.TrimSuffix(p.Base, "/") + "/responses", nil
}
