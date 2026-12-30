package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

var errMount = errors.New("dedicated project mount unavailable")

// ProjectModel is opaque to task data. A nil pointer selects the official
// upstream. A zero value disables launch after an invalid proxy configuration.
type ProjectModel = projectModel

func NewMountedProject(ctx context.Context, cfg Config, model *ProjectModel) (Backend, func(), error) {
	// Reject missing credentials before acknowledging the task as started.
	if !model.available() {
		return nil, nil, errProjectModel
	}
	root := cfg.CodexProjectRoot
	if cfg.ProjectHistory == nil || !filepath.IsAbs(cfg.ExecutablePath) || cfg.CodexInteraction == nil {
		return nil, nil, errMount
	}
	cmd := exec.CommandContext(ctx, cfg.ExecutablePath, "app-server", "--listen", "stdio://")
	cmd.Dir = root
	s, err := newProjectSession(cmd, root, cfg.ProjectHistory)
	if err != nil {
		return nil, nil, err
	}
	closeSession := func() {
		for _, f := range s.mount {
			f.Close()
		}
		os.RemoveAll(s.home)
	}
	if strings.HasPrefix(s.binary, s.home+"/") {
		closeSession()
		return nil, nil, errMount
	}
	for i, path := range []string{root, s.home, s.binary} {
		var f *os.File
		if i == 0 && cfg.ProjectInPlace && cfg.ProjectMountIdentity == "" {
			f, err = openProjectDirectory(path)
		} else if i == 0 {
			f, err = OpenProjectMount(path, cfg.ProjectMountIdentity)
		} else {
			f, err = os.Open(path)
		}
		if err != nil {
			closeSession()
			return nil, nil, err
		}
		s.mount = append(s.mount, f)
		info, e := f.Stat()
		if e != nil || !os.SameFile(info, []os.FileInfo{s.dir, s.homeInfo, s.exe}[i]) {
			closeSession()
			return nil, nil, errMount
		}
	}
	s.toolProfile = os.Getenv("MULTICA_PROJECT_TOOLCHAIN")
	s.inPlace = cfg.ProjectInPlace && cfg.ProjectMountIdentity == ""
	s.model = model
	return &codexBackend{cfg: cfg, projectSession: s}, closeSession, nil
}
