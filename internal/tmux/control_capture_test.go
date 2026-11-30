package tmux

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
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
	// The route is proven first: the server writes the buffer's own name
	// to the file and the client has to read it back.
	buffer, path := answerCaptureProof(t, server, 3, true)
	waitWritten(t, server, "capture-pane -e -b "+buffer+" -t am_x:0.0\n")
	server.send("%begin 5 4 0", "%end 5 4 0")
	waitWritten(t, server, "am_x:0.0\nsave-buffer -b "+buffer+" '"+path+"'\n")
	// tmux writes the buffer with the capture's last line break in place.
	if err := os.WriteFile(path, []byte("row one\nrow two\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	server.send("%begin 6 5 0", "%end 6 5 0")
	call.want(t, "row one\nrow two\n")
	if sent := server.writes.String(); strings.Contains(sent, "capture-pane -p") {
		t.Fatalf("commands = %q: a printed capture is the leak", sent)
	}

	closed := make(chan error, 1)
	go func() { closed <- server.control.Close() }()
	waitWritten(t, server, "delete-buffer -b "+buffer+"\n")
	server.send("%begin 7 6 0", "%end 7 6 0")
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("capture file %s outlived the client: %v", path, err)
	}
}

// A client is closed from another goroutine than the one capturing through
// it, the moment its watcher is stopped.
func TestControlCaptureAndCloseDoNotRace(t *testing.T) {
	for _, version := range []string{"3.5a", "3.6a"} {
		server := newFakeServer()
		server.send("%begin 1 0 0", "%end 1 0 0")
		call := startCapture(server.control, "am_x:0.0", 0)
		waitWritten(t, server, "#{version}")
		closed := make(chan error, 1)
		go func() { closed <- server.control.Close() }()
		server.send("%begin 2 1 0", version, "%end 2 1 0")
		// Whatever the client asks next gets an empty answer, until it is done.
		done := make(chan struct{})
		go func() {
			defer close(done)
			for block := 3; block < 40; block++ {
				select {
				case <-server.control.Done():
					return
				case <-time.After(5 * time.Millisecond):
				}
				server.send(fmt.Sprintf("%%begin %d %d 0", block, block-1), fmt.Sprintf("%%end %d %d 0", block, block-1))
			}
		}()
		<-call.text
		<-call.err
		if err := <-closed; err != nil {
			t.Fatalf("%s: Close: %v", version, err)
		}
		server.feed.Close()
		<-done
	}
}

// What the first client found out about a server is not asked again by the
// client the next selection opens.
func TestControlCaptureAsksAServerOnce(t *testing.T) {
	var known atomic.Int32
	first := newFakeServer()
	first.control.capture.known = &known
	first.send("%begin 1 0 0", "%end 1 0 0")
	call := startCapture(first.control, "am_x:0.0", 0)
	waitWritten(t, first, "#{version}")
	first.send("%begin 2 1 0", "3.5a", "%end 2 1 0")
	buffer, path := answerCaptureProof(t, first, 3, true)
	waitWritten(t, first, "capture-pane -e -b "+buffer+" -t am_x:0.0\n")
	first.send("%begin 5 4 0", "%end 5 4 0")
	waitWritten(t, first, "am_x:0.0\nsave-buffer -b "+buffer+" '"+path+"'\n")
	if err := os.WriteFile(path, []byte("row\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.send("%begin 6 5 0", "%end 6 5 0")
	call.want(t, "row")

	second := newFakeServer()
	second.control.capture.known = &known
	second.send("%begin 1 0 0", "%end 1 0 0")
	call = startCapture(second.control, "am_y:0.0", 0)
	waitWritten(t, second, " -t am_y:0.0\n")
	second.send("%begin 2 1 0", "%end 2 1 0")
	waitWritten(t, second, "save-buffer -b ")
	sent := second.writes.String()
	parts := regexp.MustCompile(`^capture-pane -e -b (am_capture_\d+_\d+) -t am_y:0\.0\nsave-buffer -b (am_capture_\d+_\d+) '([^']+)'\n$`).FindStringSubmatch(sent)
	if parts == nil || parts[1] != parts[2] || parts[1] == buffer {
		t.Fatalf("second client sent %q; want a buffered capture into a buffer of its own and nothing before it", sent)
	}
	if err := os.WriteFile(parts[3], []byte("other row\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second.send("%begin 3 2 0", "%end 3 2 0")
	call.want(t, "other row")
	t.Cleanup(func() { os.Remove(path); os.Remove(parts[3]) })
}

// answerCaptureProof plays the server's side of the proof: it acknowledges
// the set-buffer, writes the file as save-buffer would when honest is set,
// and acknowledges the save. It returns the buffer and file the client chose.
func answerCaptureProof(t *testing.T, server *fakeServer, block int, honest bool) (buffer, path string) {
	t.Helper()
	waitWritten(t, server, "set-buffer -b ")
	server.send(fmt.Sprintf("%%begin %d %d 0", block, block-1), fmt.Sprintf("%%end %d %d 0", block, block-1))
	waitWritten(t, server, "save-buffer -b ")
	deadline := time.Now().Add(2 * time.Second)
	var parts []string
	for parts == nil {
		parts = regexp.MustCompile(`set-buffer -b (am_capture_\d+_\d+) (am_capture_\d+_\d+)\nsave-buffer -b (am_capture_\d+_\d+) '([^']+)'\n`).FindStringSubmatch(server.writes.String())
		if parts == nil && time.Now().After(deadline) {
			t.Fatalf("commands = %q, want the buffer set to its own name and saved", server.writes.String())
		}
	}
	if parts[1] != parts[2] || parts[1] != parts[3] {
		t.Fatalf("proof used buffers %q, %q, %q; want one", parts[1], parts[2], parts[3])
	}
	buffer, path = parts[1], parts[4]
	if honest {
		if err := os.WriteFile(path, []byte(buffer), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	server.send(fmt.Sprintf("%%begin %d %d 0", block+1, block), fmt.Sprintf("%%end %d %d 0", block+1, block))
	return buffer, path
}

// A server that writes the file somewhere this process cannot read, as one
// in another mount namespace does, fails the proof and keeps the printed
// capture: a pane that shows beats a pane that is blank.
func TestControlCaptureKeepsPrintingWhenTheFileDoesNotComeBack(t *testing.T) {
	server := newFakeServer()
	server.send("%begin 1 0 0", "%end 1 0 0")
	call := startCapture(server.control, "am_x:0.0", 0)
	waitWritten(t, server, "#{version}")
	server.send("%begin 2 1 0", "3.4", "%end 2 1 0")
	buffer, path := answerCaptureProof(t, server, 3, false)
	waitWritten(t, server, "delete-buffer -b "+buffer+"\n")
	server.send("%begin 5 4 0", "%end 5 4 0")
	waitWritten(t, server, "capture-pane -p -e -t am_x:0.0\n")
	server.send("%begin 6 5 0", "row one", "%end 6 5 0")
	call.want(t, "row one")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("capture file %s was left behind: %v", path, err)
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
	printed.capture.chosen = true
	file, err := os.CreateTemp("", "am-capture-*")
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	path := file.Name()
	buffered.capture = captureRoute{chosen: true, leaks: true, buffer: "am_capture_test_" + id, path: path}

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
