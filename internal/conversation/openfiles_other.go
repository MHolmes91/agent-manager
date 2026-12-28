//go:build !darwin

package conversation

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// pfExiting is PF_EXITING, from the kernel's include/linux/sched.h: the
// process has begun to exit, and it stays set until the process is reaped.
const pfExiting = 0x4

// openFiles lists the paths of the files and directories pid holds open,
// from its /proc fd links.
func openFiles(pid int) ([]string, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(dir)
	// Once an exiting process has let go of its memory, Linux gives its fd
	// links to root until it is reaped, so its own user is refused them
	// while it holds nothing open.
	if errors.Is(err, fs.ErrNotExist) || (errors.Is(err, fs.ErrPermission) && exiting(pid)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		// An fd closed between the listing and this read is no longer open.
		if target, err := os.Readlink(filepath.Join(dir, entry.Name())); err == nil {
			paths = append(paths, target)
		}
	}
	return paths, nil
}

// exiting reports whether pid has begun to exit or is already gone, from the
// kernel flags in its stat line.
func exiting(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	// The command name before the fields sits in parentheses and may hold
	// spaces and parentheses of its own. After it come the state, ppid,
	// pgrp, session, tty_nr, tpgid and flags.
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 7 {
		return false
	}
	flags, err := strconv.ParseUint(string(fields[6]), 10, 64)
	return err == nil && flags&pfExiting != 0
}
