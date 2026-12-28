//go:build windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pwsh"
)

// resolveProgram leaves the path as it is. Codex installs behind a junction
// filepath.EvalSymlinks cannot follow, while opening the file can.
func resolveProgram(path string) (string, error) {
	return path, nil
}

// PaneCommand is the command as a pane's shell runs it. It names the script
// behind a batch file, which takes any argument whole.
func (cli CLI) PaneCommand(command string) string {
	script := cli.scriptFor(command)
	if script == "" {
		return command
	}
	program := strings.Fields(command)[0]
	return "& " + pwsh.Quote(script) + strings.TrimPrefix(strings.TrimSpace(command), program)
}

// scriptFor is the CLI's own script when command runs the batch file beside it.
func (cli CLI) scriptFor(command string) string {
	fields := strings.Fields(command)
	if cli.WindowsScript == "" || len(fields) == 0 {
		return ""
	}
	path, err := lookPath(fields[0])
	if err != nil || checkBatchShim(fields[0], path) == nil {
		return ""
	}
	script := filepath.Join(filepath.Dir(path), cli.WindowsScript)
	if _, err := os.Stat(script); err != nil {
		return ""
	}
	return script
}

// checkBatchShim refuses a .cmd or .bat: cmd.exe reparses its arguments, so
// a prompt holding `"` runs as commands. PowerShell prefers a .ps1 beside it,
// the pair npm installs, for a command that names no extension.
func checkBatchShim(binary, path string) error {
	ext := filepath.Ext(path)
	switch strings.ToLower(ext) {
	case ".cmd", ".bat":
	default:
		return nil
	}
	if filepath.Ext(binary) == "" {
		if _, err := os.Stat(strings.TrimSuffix(path, ext) + ".ps1"); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s is a batch file, which cannot take a prompt holding \" safely; point the CLI's command at its .exe or .ps1", path)
}
