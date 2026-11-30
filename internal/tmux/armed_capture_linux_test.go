package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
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
	if _, err := exec.LookPath(Binary); err != nil {
		t.Skip(Binary + " not installed")
	}
	// A server of its own, started in a temporary directory: tmux writes its
	// log where the server runs, and that must not be the source tree.
	socket := fmt.Sprintf("%s-waitlog-%d", testSocket, os.Getpid())
	started := t.TempDir()
	anchor := exec.Command(Binary, SocketArgs(socket, "new-session", "-d", "-s", "anchor", "sleep 600")...)
	anchor.Dir = started
	if out, err := anchor.CombinedOutput(); err != nil {
		t.Fatalf("start a server: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command(Binary, SocketArgs(socket, "kill-server")...).Run() })
	driver, err := NewWithSocket(socket)
	if err != nil {
		t.Fatalf("NewWithSocket: %v", err)
	}
	id := "wch" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if err := driver.Create(id, paneDir(), "", nil, 80, 24); err != nil {
		t.Fatalf("Create: %v", err)
	}
	control, err := driver.OpenControl(id)
	if err != nil {
		t.Fatalf("OpenControl: %v", err)
	}
	t.Cleanup(func() { control.Close() })
	reader := &armedReader{ArmedCapture: driver.ArmCapture(id), control: control}
	pidText, err := driver.run("display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatalf("server pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil {
		t.Fatalf("server pid %q: %v", pidText, err)
	}
	logFile := filepath.Join(started, fmt.Sprintf("tmux-server-%d.log", pid))
	// SIGUSR2 turns the server's log on and off.
	server, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Signal(syscall.SIGUSR2); err != nil {
		t.Fatalf("turn the server log on: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(logFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server did not start a log at %s", logFile)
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
