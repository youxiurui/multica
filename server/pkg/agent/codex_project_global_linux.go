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
func accountProviderPath() (string, error) {
	account, err := user.LookupId(strconv.Itoa(os.Geteuid()))
	if err != nil || !filepath.IsAbs(account.HomeDir) {
		return "", errProjectModel
	}
	return filepath.Join(account.HomeDir, ".codex", "config.toml"), nil
}

func globalResponsesEndpoint(path string) (string, error) {
	owner := 0
	if path != systemProviderConfig {
		owner = os.Geteuid()
		expected, err := accountProviderPath()
		if err != nil || path != expected {
			return "", errProjectModel
		}
	}
	return readGlobalProvider("/", path, owner)
}

func systemdResponsesKey(root string) (string, error) {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	uid := os.Geteuid()
	parent := filepath.Dir(dir)
	if dir != filepath.Clean(dir) || !strings.HasSuffix(dir, ".service") ||
		(parent != "/run/credentials" && parent != "/run/user/"+strconv.Itoa(uid)+"/credentials") {
		return "", errProjectModel
	}
	data, err := readTrustedModelFile(root, dir+"/multica-project-responses-key", uid, true)
	if err != nil {
		return "", errProjectModel
	}
	defer clear(data)
	return strings.TrimSuffix(string(data), "\n"), nil
}

// Open each component relative to its verified parent. Never reopen the
// pathname after checking it or follow links to other configuration files.
func readTrustedModelFile(root, path string, owner int, private bool) ([]byte, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, errProjectModel
	}
	defer func() { dir.Close() }()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, name := range parts {
		if name == "" || name == "." || name == ".." {
			return nil, errProjectModel
		}
		last := i == len(parts)-1
		flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_RDONLY
		if !last {
			flags |= unix.O_DIRECTORY | unix.O_PATH
		}
		fd, err := unix.Openat(int(dir.Fd()), name, flags, 0)
		if err == unix.ENOENT {
			return nil, os.ErrNotExist
		}
		if err != nil {
			return nil, errProjectModel
		}
		dir.Close()
		dir = os.NewFile(uintptr(fd), name)
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || (st.Uid != 0 && int(st.Uid) != owner) || st.Mode&0022 != 0 {
			return nil, errProjectModel
		}
		if last && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || (private && st.Mode&0077 != 0)) {
			return nil, errProjectModel
		}
	}
	maxSize := 1 << 20
	if private {
		maxSize = 8192
	}
	data, err := io.ReadAll(io.LimitReader(dir, int64(maxSize+1)))
	if err != nil || len(data) > maxSize {
		return nil, errProjectModel
	}
	return data, nil
}

type globalModelConfig struct {
	Model      string `toml:"model"`
	Profile    string `toml:"profile"`
	OpenAIBase string `toml:"openai_base_url"`
	Active     string `toml:"model_provider"`
	Providers  map[string]struct {
		Base   string `toml:"base_url"`
		Wire   string `toml:"wire_api"`
		OpenAI bool   `toml:"requires_openai_auth"`
		EnvKey string `toml:"env_key"`
	} `toml:"model_providers"`
}

func (cfg globalModelConfig) endpoint() (string, error) {
	p, ok := cfg.Providers[cfg.Active]
	if cfg.Active == "" || !ok || p.Wire != "responses" || p.OpenAI || p.Base == "" {
		return "", errProjectModel
	}
	return strings.TrimSuffix(p.Base, "/") + "/responses", nil
}

func readGlobalProvider(root, path string, owner int) (string, error) {
	data, err := readTrustedModelFile(root, path, owner, false)
	var cfg globalModelConfig
	if err != nil || toml.Unmarshal(data, &cfg) != nil {
		return "", errProjectModel
	}
	return cfg.endpoint()
}

// Only the daemon account's own provider can select this default. Never
// interpret an arbitrary env_key as permission to fetch an environment value.
func defaultProjectProvider(root string) (string, string, error) {
	path, err := accountProviderPath()
	if err != nil {
		return "", "", errProjectModel
	}
	data, err := readTrustedModelFile(root, path, os.Geteuid(), false)
	if err == os.ErrNotExist {
		return "", "", nil
	}
	var cfg globalModelConfig
	if err != nil || toml.Unmarshal(data, &cfg) != nil || cfg.Profile != "" || cfg.OpenAIBase != "" {
		return "", "", errProjectModel
	}
	if cfg.Active == "" || cfg.Active == "openai" {
		if _, custom := cfg.Providers["openai"]; custom {
			return "", "", errProjectModel
		}
		return "", "", nil
	}
	endpoint, err := cfg.endpoint()
	if err != nil || cfg.Providers[cfg.Active].EnvKey != globalRelayKeyVar {
		return "", "", errProjectModel
	}
	return endpoint, cfg.Model, nil
}
