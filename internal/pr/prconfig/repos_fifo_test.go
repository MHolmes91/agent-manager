//go:build !windows

package prconfig

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func mkfifo(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("no named pipes here: %v", err)
	}
}

// within fails the test when f has not returned by the deadline, which a
// read blocked on a pipe without a writer never does.
func within(t *testing.T, what string, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(3 * time.Second):
		t.Fatalf("%s blocked on a named pipe", what)
		return nil
	}
}

func TestLoadRefusesANamedPipeAsPrrsFile(t *testing.T) {
	isolate(t)
	fifo := filepath.Join(t.TempDir(), "config.toml")
	mkfifo(t, fifo)
	writeAt(t, ReposPath(), "[repos.\"acme/a\"]\n")
	err := within(t, "Load", func() error { _, err := Load(fifo); return err })
	if err == nil || !strings.Contains(err.Error(), "prr config: not a regular file") || errors.Is(err, ErrNoRepos) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadRefusesANamedPipeAsTheManagedFile(t *testing.T) {
	isolate(t)
	mkfifo(t, ReposPath())
	err := within(t, "Load", func() error { _, err := Load(writeConfig(t, "login = \"x\"\n[repos.\"acme/p\"]\n")); return err })
	if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: not a regular file") {
		t.Fatalf("err = %v", err)
	}
}

func TestWritersDoNotBlockOnANamedPipeAsPrrsFile(t *testing.T) {
	isolate(t)
	fifo := filepath.Join(t.TempDir(), "config.toml")
	mkfifo(t, fifo)
	t.Setenv("PRR_CONFIG", fifo)
	if err := within(t, "AppendRepo", func() error { _, err := AppendRepo("acme/a", ""); return err }); err != nil {
		t.Fatal(err)
	}
	if err := within(t, "RemoveRepo", func() error { return RemoveRepo("acme/a") }); err != nil {
		t.Fatal(err)
	}
}

func TestWritersRefuseANamedPipeAsTheManagedFileWithoutBlocking(t *testing.T) {
	isolate(t)
	mkfifo(t, ReposPath())
	for name, call := range map[string]func() error{
		"AppendRepo": func() error { _, err := AppendRepo("acme/a", ""); return err },
		"RemoveRepo": func() error { return RemoveRepo("acme/a") },
	} {
		err := within(t, name, call)
		if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
			t.Errorf("%s: err = %v, want a repos.toml refusal", name, err)
		}
	}
}

func TestAManagedFileSymlinkedToAPipeIsRefusedByTheReaders(t *testing.T) {
	isolate(t)
	fifo := filepath.Join(t.TempDir(), "pipe")
	mkfifo(t, fifo)
	if err := os.MkdirAll(filepath.Dir(ReposPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, ReposPath()); err != nil {
		t.Fatal(err)
	}
	err := within(t, "Load", func() error { _, err := Load(writeConfig(t, "[repos.\"acme/p\"]\n")); return err })
	if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: not a regular file") {
		t.Fatalf("err = %v", err)
	}
}

func TestAPrrSymlinkToTheManagedFileStillReachesTheIdentityCheck(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "[repos.\"acme/a\"]\n")
	prr := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(ReposPath(), prr); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRR_CONFIG", prr)
	if _, err := AppendRepo("acme/b", ""); err == nil || !strings.Contains(err.Error(), "prr's config file") {
		t.Fatalf("err = %v, want the refusal to write prr's file", err)
	}
}
