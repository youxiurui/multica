package agent

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Reject extra config layers, including project files introduced between
// thread creation and resume. An empty MCP map cannot clear merged settings.
func validateProjectLayers(root string) error {
	if runtime.GOOS != "linux" || !filepath.IsAbs(root) || filepath.Clean(root) != root || filepath.Dir(root) == root || strings.ContainsAny(root, "*?[]") {
		return errors.New("unsupported project root")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root {
		return errors.New("project directory changed")
	}
	paths := []string{"/etc/codex/config.toml", "/etc/codex/requirements.toml", "/etc/codex/managed_config.toml"}
	for dir := root; ; dir = filepath.Dir(dir) {
		paths = append(paths, filepath.Join(dir, ".codex", "config.toml"))
		if filepath.Dir(dir) == dir {
			break
		}
	}
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			return errors.New("additional Codex configuration layer is not allowed")
		}
	}
	return nil
}

// prepareProjectCommand owns the entire child environment and config before
// Start. The caller owns cleanup of the returned private process directory.
func prepareProjectCommand(cmd *exec.Cmd, root string) (string, error) {
	if err := validateProjectLayers(root); err != nil {
		return "", err
	}
	if cmd.Dir != root || !filepath.IsAbs(cmd.Path) || len(cmd.Args) < 2 || !slices.Equal(cmd.Args[1:], []string{"app-server", "--listen", "stdio://"}) {
		return "", errors.New("unsupported project launch")
	}
	binary, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(binary, ".js") {
		bins, _ := filepath.Glob(filepath.Join(filepath.Dir(binary), "../node_modules/@openai/codex-linux-*/vendor/*/bin/codex"))
		if len(bins) != 1 {
			return "", errors.New("native Codex executable required")
		}
		binary, err = filepath.EvalSymlinks(bins[0])
		if err != nil {
			return "", err
		}
	}
	if filepath.Base(binary) != "codex" || strings.HasPrefix(binary, root+"/") {
		return "", errors.New("invalid native Codex executable")
	}
	home, err := os.MkdirTemp("", "codex-project-")
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) { os.RemoveAll(home); return "", err }
	if strings.HasPrefix(home, root+"/") {
		return fail(errors.New("project process home must be external"))
	}
	config := map[string]any{
		"default_permissions": "multica-project", "approval_policy": "on-request", "web_search": "disabled",
		"features": map[string]bool{"request_permissions_tool": true, "apps": false, "plugins": false, "hooks": false},
		"permissions": map[string]any{"multica-project": map[string]any{
			"filesystem": map[string]string{":minimal": "read", root: "write", binary: "read"},
			"network":    map[string]bool{"enabled": false},
		}},
	}
	data, err := toml.Marshal(config)
	if err != nil {
		return fail(err)
	}
	if err = os.WriteFile(filepath.Join(home, "config.toml"), data, 0600); err != nil {
		return fail(err)
	}
	cmd.Path = binary
	cmd.Args[0] = binary
	pinProjectTrust(cmd, root)
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "XDG_CONFIG_HOME=" + home, "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	return home, nil
}

// Set trust in the launch arguments, outside mutable project configuration.
func pinProjectTrust(cmd *exec.Cmd, root string) {
	key, _ := json.Marshal(root)
	cmd.Args = append(cmd.Args, "-c", `projects={`+string(key)+`={trust_level="untrusted"}}`)
}
