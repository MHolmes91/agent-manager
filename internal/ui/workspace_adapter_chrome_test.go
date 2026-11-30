package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

// The startup pass restyles the sessions tmux still holds and steps over
// the rows whose window is gone, which on a long-used profile is most of
// them.
func TestStartupChromeReachesOnlyLiveSessions(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	createSession(t, m, "alive", t.TempDir(), "")
	createSession(t, m, "gone", t.TempDir(), "")
	var alive, gone store.Session
	for _, sess := range m.sessionRows() {
		switch sess.Name {
		case "alive":
			alive = sess
		case "gone":
			gone = sess
		}
	}
	if err := m.services.tmux.Kill(gone.ID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if err := m.services.tmux.SetLabel(alive.ID, "stale"); err != nil {
		t.Fatalf("SetLabel: %v", err)
	}

	if msg := m.refreshExistingSessionUX(); msg != nil {
		t.Fatalf("startup chrome pass = %v, want no message", msg)
	}

	label, err := m.services.tmux.Display(alive.ID, "#{status-left}")
	if err != nil {
		t.Fatalf("read label: %v", err)
	}
	if !strings.Contains(label, "alive") {
		t.Fatalf("status-left = %q, want the live session's name back", label)
	}
	if m.services.tmux.Exists(gone.ID) {
		t.Fatal("the pass must not bring back a session whose window is gone")
	}
}

// The pass used to start a tmux process for every stored row to ask whether
// its window was there, and nothing but its duration said so. A wrapper on
// PATH logs every tmux process the pass starts: none of them may be a
// question about one row, however many rows have no window.
func TestStartupChromeAsksTmuxOnceNotOncePerStoredRow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the wrapper that logs tmux processes is a shell script")
	}
	m := buildModel(t)
	createSession(t, m, "alive", t.TempDir(), "")
	for _, name := range []string{"gone one", "gone two", "gone three", "gone four"} {
		createSession(t, m, name, t.TempDir(), "")
	}
	for _, sess := range m.sessionRows() {
		if sess.Name == "alive" {
			continue
		}
		if err := m.services.tmux.Kill(sess.ID); err != nil {
			t.Fatalf("kill: %v", err)
		}
	}

	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "invocations")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + tmux.ShellQuote(log) + "\nexec " + tmux.ShellQuote(realTmux) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	logged, err := tmux.NewWithSocket(m.services.tmux.SocketName())
	if err != nil {
		t.Fatal(err)
	}
	direct := m.services.tmux
	m.services.tmux = logged
	t.Cleanup(func() { m.services.tmux = direct })

	if msg := m.refreshExistingSessionUX(); msg != nil {
		t.Fatalf("startup chrome pass = %v, want no message", msg)
	}
	invocations, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the pass started no tmux process through PATH: %v", err)
	}
	if asked := strings.Count(string(invocations), "has-session"); asked != 0 {
		t.Fatalf("the pass asked tmux about %d rows one at a time:\n%s", asked, invocations)
	}
	if listings := strings.Count(string(invocations), "list-panes"); listings != 1 {
		t.Fatalf("the pass listed panes %d times, want once:\n%s", listings, invocations)
	}
}
