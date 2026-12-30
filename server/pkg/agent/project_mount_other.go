//go:build !linux

package agent

import (
	"os"
	"os/exec"
)

func ProjectMount(string) (*os.File, error)                 { return nil, errMount }
func (s *codexProjectSession) mountCommand(*exec.Cmd) error { return errMount }

func OpenProjectMount(string, string) (*os.File, error) { return nil, errMount }

func openProjectDirectory(string) (*os.File, error) { return nil, errMount }
