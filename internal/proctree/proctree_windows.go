//go:build windows

package proctree

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Entry is one process: its id, its parent's id, and its executable name
// lowercased without the .exe suffix, the way ps -o comm names it. PPID is 0
// once the parent has exited.
type Entry struct {
	PID, PPID int
	Name      string
}

// Snapshot lists every process on the machine at one instant.
func Snapshot() ([]Entry, error) {
	handle, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	defer windows.CloseHandle(handle)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var entries []Entry
	for err = windows.Process32First(handle, &entry); err == nil; err = windows.Process32Next(handle, &entry) {
		name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		entries = append(entries, Entry{
			PID:  int(entry.ProcessID),
			PPID: int(entry.ParentProcessID),
			Name: strings.TrimSuffix(name, ".exe"),
		})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("process snapshot: %w", err)
	}
	dropReusedParents(entries, started)
	return entries, nil
}

// dropReusedParents clears a parent that started after its child. Windows
// keeps the id of a parent that exited and gives that id to a new process,
// which then reads as the parent of a process it never started.
func dropReusedParents(entries []Entry, started func(pid int) (int64, bool)) {
	for i, entry := range entries {
		own, known := started(entry.PID)
		parent, parentKnown := started(entry.PPID)
		if known && parentKnown && parent > own {
			entries[i].PPID = 0
		}
	}
}

// started is when pid was created, in nanoseconds. It is unknown for a
// process this user may not open.
func started(pid int) (int64, bool) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(handle)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	return created.Nanoseconds(), true
}
