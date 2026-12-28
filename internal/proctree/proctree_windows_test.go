//go:build windows

package proctree

import (
	"os"
	"testing"
)

func TestDropReusedParentsClearsAParentYoungerThanItsChild(t *testing.T) {
	started := map[int]int64{10: 100, 20: 200, 30: 300}
	entries := []Entry{{PID: 20, PPID: 10}, {PID: 10, PPID: 30}, {PID: 30, PPID: 99}}
	dropReusedParents(entries, func(pid int) (int64, bool) {
		at, ok := started[pid]
		return at, ok
	})
	for i, want := range []int{10, 0, 99} {
		if entries[i].PPID != want {
			t.Errorf("parent of %d = %d, want %d", entries[i].PID, entries[i].PPID, want)
		}
	}
}

func TestSnapshotKeepsTheParentOfThisProcess(t *testing.T) {
	entries, err := Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.PID == os.Getpid() {
			if entry.PPID != os.Getppid() {
				t.Fatalf("parent = %d, want %d", entry.PPID, os.Getppid())
			}
			return
		}
	}
	t.Fatal("this process is not in the snapshot")
}
