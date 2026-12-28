//go:build !windows

package conversation

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

// An agent that has quit but that its parent has not reaped yet holds no
// files, so the moment it quits does not fail the look.
func TestHeldConversationOfAnAgentThatExitedAndWasNotReaped(t *testing.T) {
	agent := Agent{PID: unreapedChild(t), Recorded: time.Now()}
	if paths, err := openFiles(agent.PID); err != nil || len(paths) != 0 {
		t.Fatalf("files an unreaped process holds = %v, %v; want none", paths, err)
	}
	if id, err := Held(agent, filepath.Base); err != nil || id != "" {
		t.Fatalf("unreaped agent = %q, %v; want nothing", id, err)
	}
}

// unreapedChild starts a child that exits at once and stays unwaited until
// the test ends, and returns its pid once ps shows it a zombie.
func unreapedChild(t *testing.T) int {
	child := exec.Command("true")
	testenv.Must(t, child.Start())
	t.Cleanup(func() { child.Wait() })
	pid := strconv.Itoa(child.Process.Pid)
	if !testenv.WaitFor(10*time.Second, func() bool {
		out, _ := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
		return strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
	}) {
		t.Fatal("the child never became a zombie")
	}
	return child.Process.Pid
}
