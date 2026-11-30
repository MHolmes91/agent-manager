package tmux

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tmux keeps a channel that was waited on and then signaled for as long as
// the server lives, so a read that left its channel behind would grow the
// server a little with every frame: the leak this reader exists to avoid,
// only smaller. The server's own log says what it added and what it removed.
func TestArmedCaptureLeavesNoWaitChannelOnTheServer(t *testing.T) {
	driver, _, reader := armedPane(t)
	pidText, err := driver.run("display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatalf("server pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil {
		t.Fatalf("server pid %q: %v", pidText, err)
	}
	// SIGUSR2 turns the server's log on and off; it is written in the
	// directory the server runs in.
	started, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		t.Fatalf("where the server runs: %v", err)
	}
	logFile := filepath.Join(started, fmt.Sprintf("tmux-server-%d.log", pid))
	_ = os.Remove(logFile)
	server, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Signal(syscall.SIGUSR2); err != nil {
		t.Fatalf("turn the server log on: %v", err)
	}
	t.Cleanup(func() {
		_ = server.Signal(syscall.SIGUSR2)
		_ = os.Remove(logFile)
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(logFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Skipf("this tmux did not start a log at %s", logFile)
		}
		time.Sleep(20 * time.Millisecond)
	}
	const reads = 12
	for range reads {
		readArmed(t, reader)
		waiting(t, reader)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	reader.Close(ctx)
	cancel()
	var added, removed int
	deadline = time.Now().Add(5 * time.Second)
	for {
		text, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read the server log: %v", err)
		}
		added = strings.Count(string(text), "add wait channel am_read_")
		removed = strings.Count(string(text), "remove wait channel am_read_")
		if added >= reads && removed == added {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the server added %d wait channels for %d reads and removed %d; every one it adds has to go", added, reads, removed)
}
