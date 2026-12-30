package agent

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

const projectToolCache = "/run/multica-work"

// A session owns its private home across sequential process launches. Never
// import a caller-provided CODEX_HOME or attach it to a pooled process.
type codexProjectSession struct {
	inPlace, maskNodeModules       bool
	toolProfile                    string
	mount                          []*os.File
	model                          *projectModel
	history                        *ProjectHistory
	root, home, binary, launcher   string
	config                         []byte
	dir, homeInfo, configInfo, exe os.FileInfo
	env                            []string
}

func (s *codexProjectSession) check() error {
	if err := validateProjectLayers(s.root); err != nil {
		return err
	}
	cfg := filepath.Join(s.home, "config.toml")
	for path, info := range map[string]os.FileInfo{s.root: s.dir, s.home: s.homeInfo, cfg: s.configInfo, s.binary: s.exe} {
		now, err := os.Lstat(path)
		if err != nil || info == nil || !os.SameFile(info, now) || now.Mode() != info.Mode() {
			return errors.New("Codex project binding changed")
		}
	}
	raw, err := os.ReadFile(cfg)
	if err != nil || !bytes.Equal(raw, s.config) {
		return errors.New("Codex project configuration changed")
	}
	return nil
}

func (s *codexProjectSession) bind(cmd *exec.Cmd, root string) error {
	if root != s.root || cmd.Dir != root || cmd.Path != s.launcher || !slices.Equal(cmd.Args[1:], []string{"app-server", "--listen", "stdio://"}) {
		return errors.New("Codex project launch changed")
	}
	cmd.Path = s.binary
	cmd.Args[0] = s.binary
	pinProjectTrust(cmd, root)
	cmd.Env = slices.Clone(s.env)
	return s.check()
}

// Construct only from a trusted native launcher and a private process home.
// The task payload cannot supply a home, config, or provider override.
func newProjectSession(cmd *exec.Cmd, root string, history *ProjectHistory) (*codexProjectSession, error) {
	launcher := cmd.Path
	if history != nil && (history.Root != root || history.User == "" || history.Device == "" || history.Workspace == "" || history.Runtime == "" || history.Agent == "" || history.Project == "" || history.Chat == "" || (history.Thread == "") != (history.Digest == "")) {
		return nil, errHistory
	}
	home, err := prepareProjectCommand(cmd, root)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, "config.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		os.RemoveAll(home)
		return nil, err
	}
	s := &codexProjectSession{root: root, home: home, binary: cmd.Path, launcher: launcher, env: slices.Clone(cmd.Env), config: data}
	if history != nil {
		snapshot := *history
		s.history = &snapshot
	}
	for name, dest := range map[string]*os.FileInfo{root: &s.dir, home: &s.homeInfo, path: &s.configInfo, cmd.Path: &s.exe} {
		*dest, err = os.Lstat(name)
		if err != nil {
			os.RemoveAll(home)
			return nil, err
		}
	}
	return s, nil
}
