//go:build linux

package agent

import (
	"os/exec"
	"testing"
)

func TestProjectIdentityRejectsInheritedFiles(t *testing.T) {
	cmd := exec.Command("/bin/true")
	if isolateProjectProcess(cmd) == nil {
		t.Fatal("inherited environment allowed")
	}
	cmd.Env = []string{"LANG=C"}
	cmd.ExtraFiles = append(cmd.ExtraFiles, nil)
	if isolateProjectProcess(cmd) == nil {
		t.Fatal("accepted inherited descriptor")
	}
}
