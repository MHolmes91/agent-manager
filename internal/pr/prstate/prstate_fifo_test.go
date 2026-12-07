//go:build !windows

package prstate

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestANamedPipeOpensNoStoreAndNeverBlocks(t *testing.T) {
	for _, name := range []string{"links.json", "handled.json", "hidden.json"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pr")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			fifo := filepath.Join(dir, name)
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Skipf("no named pipes here: %v", err)
			}
			type result struct {
				s   *Store
				err error
			}
			done := make(chan result, 1)
			go func() {
				s, err := Open(dir)
				done <- result{s, err}
			}()
			select {
			case got := <-done:
				if got.s != nil || got.err == nil || !strings.Contains(got.err.Error(), name) || !strings.Contains(got.err.Error(), "not a regular file") {
					t.Fatalf("Open = %v, %v; want no store and an error naming %s", got.s, got.err, name)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("Open blocked on a named pipe at %s", name)
			}
			if info, err := os.Lstat(fifo); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
				t.Fatalf("the pipe was moved or replaced: %v", err)
			}
		})
	}
}
