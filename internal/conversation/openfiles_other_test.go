//go:build linux

package conversation

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
	"golang.org/x/sys/unix"
)

// A live process that refuses its fd links, such as one that made itself
// undumpable the way ssh-agent does, is a failure to report, not a process
// that holds nothing.
func TestOpenFilesReportsARefusalFromALiveProcess(t *testing.T) {
	if os.Getenv(undumpableEnv) != "" {
		holdUndumpable()
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads the fd links of every process")
	}
	child := exec.Command(os.Args[0], "-test.run=^TestOpenFilesReportsARefusalFromALiveProcess$")
	child.Env = append(os.Environ(), undumpableEnv+"=1")
	stdin, err := child.StdinPipe()
	testenv.Must(t, err)
	stdout, err := child.StdoutPipe()
	testenv.Must(t, err)
	testenv.Must(t, child.Start())
	t.Cleanup(func() {
		stdin.Close()
		if err := child.Wait(); err != nil {
			t.Errorf("wait for the undumpable child: %v", err)
		}
	})
	if line, err := bufio.NewReader(stdout).ReadString('\n'); line != "undumpable\n" {
		t.Fatalf("the child never made itself undumpable: %q, %v", line, err)
	}
	if paths, err := openFiles(child.Process.Pid); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("files a live process refuses = %v, %v; want the refusal", paths, err)
	}
}

const undumpableEnv = "AM_CONVERSATION_UNDUMPABLE"

func holdUndumpable() {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("undumpable")
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}
