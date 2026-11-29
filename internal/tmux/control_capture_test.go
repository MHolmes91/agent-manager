package tmux

import (
	"context"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCapturePrintLeaksFrom32UntilTheFixIn36(t *testing.T) {
	for version, leaks := range map[string]bool{
		"3.1c": false, "3.2": true, "3.2a": true, "3.3a": true, "3.4": true, "3.5": true, "3.5a\n": true,
		"3.6": false, "3.6a": false, "next-3.6": false, "3.7b": false, "4.0": false, "2.9a": false,
		"": false, "openbsd-7.7": false, "master": false,
	} {
		if got := capturePrintLeaks(version); got != leaks {
			t.Errorf("capturePrintLeaks(%q) = %t, want %t", version, got, leaks)
		}
	}
}

func TestQuoteControlPathKeepsOneArgument(t *testing.T) {
	for path, want := range map[string]string{
		"/tmp/am-capture-1":       "'/tmp/am-capture-1'",
		"/tmp/with space/capture": "'/tmp/with space/capture'",
		"/tmp/it's/capture":       `'/tmp/it'\''s/capture'`,
		"/tmp/#{pane_id}/capture": "'/tmp/##{pane_id}/capture'",
	} {
		if got := quoteControlPath(path); got != want {
			t.Errorf("quoteControlPath(%q) = %q, want %q", path, got, want)
		}
	}
}

// capture is one CapturePaneContext call running against a fake server.
type captureCall struct {
	text chan string
	err  chan error
}

func startCapture(control *Control, target string, history int) captureCall {
	call := captureCall{text: make(chan string, 1), err: make(chan error, 1)}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		text, err := control.CapturePaneContext(ctx, target, history)
		call.text <- text
		call.err <- err
	}()
	return call
}

func (c captureCall) want(t *testing.T, want string) {
	t.Helper()
	select {
	case text := <-c.text:
		if err := <-c.err; err != nil {
			t.Fatalf("capture: %v", err)
		}
		if text != want {
			t.Fatalf("capture = %q, want %q", text, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("capture never returned")
	}
}

// A server that frees what it prints keeps the one-command capture.
func TestControlCapturePrintsWhereTheServerFreesIt(t *testing.T) {
	server := newFakeServer()
	server.send("%begin 1 0 0", "%end 1 0 0")
	call := startCapture(server.control, "am_x:0.0", 0)
	waitWritten(t, server, "#{version}")
	server.send("%begin 2 1 0", "3.6a", "%end 2 1 0")
	waitWritten(t, server, "capture-pane -p -e -t am_x:0.0\n")
	server.send("%begin 3 2 0", "row one", "row two", "%end 3 2 0")
	call.want(t, "row one\nrow two")

	// The version is asked once; history rides the same command.
	call = startCapture(server.control, "am_x:0.0", 40)
	waitWritten(t, server, "capture-pane -p -e -t am_x:0.0 -S -40 -E -\n")
	server.send("%begin 4 3 0", "older", "row one", "%end 4 3 0")
	call.want(t, "older\nrow one")
	if asked := strings.Count(server.writes.String(), "#{version}"); asked != 1 {
		t.Fatalf("asked the version %d times, want once", asked)
	}
}

// A server that keeps every printed capture is read through a paste buffer
// and a file instead, and nothing is ever printed to the control client.
func TestControlCaptureGoesThroughABufferWhereThePrintLeaks(t *testing.T) {
	server := newFakeServer()
	server.send("%begin 1 0 0", "%end 1 0 0")
	call := startCapture(server.control, "am_x:0.0", 0)
	waitWritten(t, server, "#{version}")
	server.send("%begin 2 1 0", "3.5a", "%end 2 1 0")
	waitWritten(t, server, " -t am_x:0.0\n")
	server.send("%begin 3 2 0", "%end 3 2 0")
	waitWritten(t, server, "save-buffer -b ")
	sent := server.writes.String()
	parts := regexp.MustCompile(`capture-pane -e -b (am_capture_\d+_\d+) -t am_x:0\.0\nsave-buffer -b (am_capture_\d+_\d+) '([^']+)'\n$`).FindStringSubmatch(sent)
	if parts == nil || parts[1] != parts[2] {
		t.Fatalf("commands = %q, want a buffered capture then a save of the same buffer", sent)
	}
	if strings.Contains(sent, "capture-pane -p") {
		t.Fatalf("commands = %q: a printed capture is the leak", sent)
	}
	path := parts[3]
	// tmux writes the buffer with the capture's last line break in place.
	if err := os.WriteFile(path, []byte("row one\nrow two\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server.send("%begin 4 3 0", "%end 4 3 0")
	call.want(t, "row one\nrow two\n")

	closed := make(chan error, 1)
	go func() { closed <- server.control.Close() }()
	waitWritten(t, server, "delete-buffer -b "+parts[1]+"\n")
	server.send("%begin 5 4 0", "%end 5 4 0")
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("capture file %s outlived the client: %v", path, err)
	}
}

// Both routes have to hand the watcher the same text for the same pane, on
// whichever tmux runs the suite.
func TestControlCaptureRoutesAgreeOnALivePane(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the manager does not use psmux control mode")
	}
	driver := requireTmux(t)
	id := "cap" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if err := driver.Create(id, paneDir(), "", nil, 80, 24); err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { driver.Kill(id) })
	if err := driver.SendText(id, `clear; i=0; while [ $i -lt 40 ]; do printf '\033[31mrow %d\033[0m 界 \033[1;44m bold on blue \033[0m\n' $i; i=$((i+1)); done; echo capture-routes-ready`); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	target := PaneTarget(id)
	printed, buffered := openControl(t, driver, id), openControl(t, driver, id)
	// Pin each client to one route, whatever this server's version says.
	printed.capture.once.Do(func() {})
	buffered.capture.once.Do(func() {
		file, err := os.CreateTemp("", "am-capture-*")
		if err != nil {
			t.Fatal(err)
		}
		file.Close()
		buffered.capture.leaks, buffered.capture.buffer, buffered.capture.path = true, "am_capture_test_"+id, file.Name()
	})
	path := buffered.capture.path

	deadline := time.Now().Add(10 * time.Second)
	for {
		text, err := printed.Command("capture-pane -p -t " + target)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if strings.Contains(text, "\ncapture-routes-ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pane never finished printing: %q", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, history := range []int{0, 30} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		want, err := printed.CapturePaneContext(ctx, target, history)
		if err != nil {
			t.Fatalf("printed capture: %v", err)
		}
		got, err := buffered.CapturePaneContext(ctx, target, history)
		cancel()
		if err != nil {
			t.Fatalf("buffered capture: %v", err)
		}
		if got != want {
			t.Fatalf("history %d: buffered capture = %q, printed capture = %q", history, got, want)
		}
		if !strings.Contains(got, "\x1b[") || !strings.Contains(got, "界") {
			t.Fatalf("history %d: capture lost its colors or its wide characters: %q", history, got)
		}
	}

	if err := buffered.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("capture file %s outlived the client: %v", path, err)
	}
	buffers, err := driver.run("list-buffers", "-F", "#{buffer_name}")
	if err != nil {
		t.Fatalf("list-buffers: %v", err)
	}
	if strings.Contains(buffers, "am_capture_test_"+id) {
		t.Fatalf("the capture buffer outlived the client: %q", buffers)
	}
}

func openControl(t *testing.T, driver *Driver, id string) *Control {
	t.Helper()
	control, err := driver.OpenControl(id)
	if err != nil {
		t.Fatalf("OpenControl: %v", err)
	}
	t.Cleanup(func() { control.Close() })
	return control
}
