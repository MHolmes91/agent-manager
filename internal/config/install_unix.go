//go:build !windows

package config

import "path/filepath"

func resolveProgram(path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

// PaneCommand is the command as a pane's shell runs it.
func (cli CLI) PaneCommand(command string) string {
	return command
}

func (cli CLI) scriptFor(string) string {
	return ""
}

// checkBatchShim has nothing to refuse where no cmd.exe parses arguments.
func checkBatchShim(string, string) error {
	return nil
}
