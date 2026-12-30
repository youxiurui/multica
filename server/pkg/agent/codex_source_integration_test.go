//go:build agentintegration && linux

package agent

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Probe the installed transport rather than assuming that exec flags work
// on app-server. New releases may add a dedicated config-source switch.
func TestProjectSources(t *testing.T) {
	requireRealAgentSmoke(t)
	home := t.TempDir()
	for _, transport := range []string{"exec", "app-server"} {
		cmd := exec.CommandContext(t.Context(), "codex", transport, "--help")
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + os.Getenv("PATH")}
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err)
		}
		help := string(data)
		if transport == "app-server" && !strings.Contains(help, "--config") {
			t.Fatal("missing app-server config override")
		}
		t.Logf("%s ignore-user-config=%t ignore-project-config=%t", transport, strings.Contains(help, "--ignore-user-config"), strings.Contains(help, "--ignore-project-config"))
	}
}
