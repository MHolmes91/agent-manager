//go:build windows

package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

func touch(t *testing.T, path string) {
	t.Helper()
	testenv.Must(t, os.WriteFile(path, []byte("@echo off\n"), 0o644))
}

func resolveTo(t *testing.T, path string) {
	t.Helper()
	orig := lookPath
	lookPath = func(string) (string, error) { return path, nil }
	t.Cleanup(func() { lookPath = orig })
}

// cmd.exe parses the arguments of a batch file again, and PowerShell's
// escaped quote ends an argument there, so a .cmd or .bat with no .ps1
// beside it cannot take a prompt holding a double quote whole.
func TestCheckInstalledRefusesABatchFileAlone(t *testing.T) {
	for _, ext := range []string{".cmd", ".bat", ".CMD"} {
		shim := filepath.Join(t.TempDir(), "tool"+ext)
		touch(t, shim)
		resolveTo(t, shim)
		err := CheckInstalled("tool --flag")
		if err == nil || !strings.Contains(err.Error(), "batch file") || !strings.Contains(err.Error(), shim) {
			t.Fatalf("%s: got %v", ext, err)
		}
	}
}

// npm installs a .ps1 beside every .cmd, and PowerShell runs the script
// for a command naming no extension; one naming the .cmd runs the .cmd.
func TestCheckInstalledTrustsThePS1BesideABatchFile(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "tool.cmd")
	touch(t, shim)
	touch(t, filepath.Join(dir, "tool.ps1"))
	resolveTo(t, shim)
	for _, command := range []string{"tool", filepath.ToSlash(filepath.Join(dir, "tool"))} {
		if err := CheckInstalled(command + " --flag"); err != nil {
			t.Fatalf("%s with a .ps1 beside the .cmd: %v", command, err)
		}
	}
	for _, command := range []string{"tool.cmd", shim, filepath.ToSlash(shim)} {
		if err := CheckInstalled(command + " --flag"); err == nil {
			t.Fatalf("%s names the .cmd, which runs instead of the .ps1", command)
		}
	}
}

func TestCheckInstalledAcceptsAnExe(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tool.exe")
	touch(t, exe)
	resolveTo(t, exe)
	if err := CheckInstalled("tool --flag"); err != nil {
		t.Fatalf("exe: %v", err)
	}
}

// Muse installs a batch file that only hands its arguments to a hidden
// script, with no .ps1 of its own name.
func TestAPaneRunsTheScriptBehindABatchFile(t *testing.T) {
	dir := t.TempDir()
	shim, script := filepath.Join(dir, "tool.cmd"), filepath.Join(dir, ".tool-launcher.ps1")
	touch(t, shim)
	resolveTo(t, shim)
	cli := CLI{WindowsScript: ".tool-launcher.ps1"}
	if err := cli.CheckInstalled("tool --flag"); err == nil {
		t.Fatal("a batch file without its script was accepted")
	}
	touch(t, script)
	if err := cli.CheckInstalled("tool --flag"); err != nil {
		t.Fatalf("with the script beside it: %v", err)
	}
	if got, want := cli.PaneCommand(`tool --prompt 'say "hi"'`), "& '"+script+`' --prompt 'say "hi"'`; got != want {
		t.Fatalf("pane command = %s, want %s", got, want)
	}
}

// filepath.EvalSymlinks fails on some junctions the file opens through.
func TestInstalledVersionReadsAProgramBehindAJunction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "release")
	testenv.Must(t, os.Mkdir(target, 0o755))
	touch(t, filepath.Join(target, "tool.exe"))
	link := filepath.Join(dir, "bin")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	resolveTo(t, filepath.Join(link, "tool.exe"))
	orig := readVersionOutput
	readVersionOutput = func(string) ([]byte, error) { return []byte("tool 1.2.3"), nil }
	t.Cleanup(func() { readVersionOutput = orig })
	if version, _, err := installedVersion("tool"); err != nil || version != "1.2.3" {
		t.Fatalf("version = %q, %v", version, err)
	}
}
