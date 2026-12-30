package agent

import (
	"errors"
	"os/exec"
	"runtime"
)

// Only the project app-server enters the namespaces. Keep its parent and
// model transport outside the child's procfs. The UID mapping is local to
// this namespace and does not grant a separate host filesystem identity.
func isolateProjectProcess(cmd *exec.Cmd) error {
	if runtime.GOOS != "linux" || len(cmd.Env) == 0 || len(cmd.ExtraFiles) != 0 || len(cmd.Args) == 0 || cmd.Path != cmd.Args[0] {
		return errors.New("invalid isolated project command")
	}
	const launcher = "/usr/bin/unshare"
	cmd.Args = append([]string{launcher, "--user", "--map-user=65534", "--map-group=65534",
		"--pid", "--fork", "--kill-child", "--mount-proc", "--propagation", "private",
		"/usr/bin/setpriv", "--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--"}, cmd.Args...)
	cmd.Path = launcher
	return nil
}
