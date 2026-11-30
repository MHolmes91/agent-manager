package tmux

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

var captureSeq atomic.Uint64

// tmux 3.2 through 3.5a never frees the text of a capture-pane -p that a
// control client asked for: the print path for control clients skips the
// free every other client gets (fixed in 3.6). A watcher captures on every
// pane change, so on those servers each frame stayed in the server for good.
// There the capture goes into a paste buffer, which tmux owns and replaces,
// and the server writes it to a file this client reads back.
type captureRoute struct {
	// mu guards the fields below, and holds the buffer and the file for one
	// capture at a time: a frame and a scrollback read ask on two
	// goroutines, and a close arrives on a third.
	mu     sync.Mutex
	chosen bool
	// leaks is whether this server keeps a printed capture.
	leaks  bool
	buffer string
	path   string
	// known is what an earlier client on this driver's server found, so a
	// client opened for each selection does not ask again.
	known *atomic.Int32
}

const (
	captureUnknown int32 = iota
	capturePrinted
	captureBuffered
)

// CapturePaneContext reads target's pane over the control pipe, with history
// rows above the visible ones when history is positive, in the shape
// capture-pane -p -e answers a control client with.
func (c *Control) CapturePaneContext(ctx context.Context, target string, history int) (string, error) {
	rows := ""
	if history > 0 {
		rows = " -S -" + strconv.Itoa(history) + " -E -"
	}
	c.capture.mu.Lock()
	if !c.capture.chosen {
		c.chooseCaptureRoute(ctx)
		c.capture.chosen = true
	}
	if !c.capture.leaks {
		c.capture.mu.Unlock()
		return c.commandContext(ctx, "capture-pane -p -e -t "+target+rows, 1)
	}
	defer c.capture.mu.Unlock()
	if _, err := c.commandContext(ctx, "capture-pane -e -b "+c.capture.buffer+" -t "+target+rows, 1); err != nil {
		return "", err
	}
	pane, err := c.savedBuffer(ctx)
	if err != nil {
		return "", err
	}
	// The printed form drops the capture's last line break; the buffer keeps it.
	return strings.TrimSuffix(pane, "\n"), nil
}

// savedBuffer has the server write the capture buffer to the capture file
// and reads it back.
func (c *Control) savedBuffer(ctx context.Context) (string, error) {
	if _, err := c.commandContext(ctx, "save-buffer -b "+c.capture.buffer+" "+quoteControlPath(c.capture.path), 1); err != nil {
		return "", err
	}
	saved, err := os.ReadFile(c.capture.path)
	if err != nil {
		return "", fmt.Errorf("control capture: %w", err)
	}
	return string(saved), nil
}

// chooseCaptureRoute runs under the route's lock, once a client. It asks the
// server its version, and on a server that
// leaks it proves the buffered route before trusting it: the file has to come
// back holding what the server was told to write, which it does not when
// the server sees another filesystem than this process does. Anything
// short of that leaves the printed capture in place: it shows the pane
// correctly, which matters more than what it costs.
func (c *Control) chooseCaptureRoute(ctx context.Context) {
	known := captureUnknown
	if c.capture.known != nil {
		known = c.capture.known.Load()
	}
	if known == capturePrinted {
		return
	}
	if known == captureUnknown {
		version, err := c.commandContext(ctx, `display-message -p "#{version}"`, 1)
		if err != nil {
			return
		}
		if !capturePrintLeaks(version) {
			c.rememberCaptureRoute(capturePrinted)
			return
		}
	}
	file, err := os.CreateTemp("", "am-capture-*")
	if err != nil {
		return
	}
	c.capture.path = file.Name()
	c.capture.buffer = fmt.Sprintf("am_capture_%d_%d", os.Getpid(), captureSeq.Add(1))
	if err := file.Close(); err == nil {
		if known == captureBuffered {
			c.capture.leaks = true
			return
		}
		if _, err = c.commandContext(ctx, "set-buffer -b "+c.capture.buffer+" "+c.capture.buffer, 1); err == nil {
			if saved, err := c.savedBuffer(ctx); err == nil && saved == c.capture.buffer {
				c.capture.leaks = true
				c.rememberCaptureRoute(captureBuffered)
				return
			}
		}
	}
	_, _ = c.commandContext(ctx, "delete-buffer -b "+c.capture.buffer, 1)
	_ = os.Remove(c.capture.path)
}

func (c *Control) rememberCaptureRoute(route int32) {
	if c.capture.known != nil {
		c.capture.known.Store(route)
	}
}

// releaseCapture drops what the buffered route left behind. The buffer goes
// while the client can still ask; the file goes either way. A capture that
// arrives after it prints, so nothing is left behind a second time.
func (c *Control) releaseCapture(ctx context.Context) {
	c.capture.mu.Lock()
	defer c.capture.mu.Unlock()
	buffered := c.capture.leaks
	c.capture.chosen, c.capture.leaks = true, false
	if !buffered {
		return
	}
	_, _ = c.commandContext(ctx, "delete-buffer -b "+c.capture.buffer, 1)
	_ = os.Remove(c.capture.path)
}

// capturePrintLeaks reports whether a server of this version keeps the text
// of every capture printed to a control client. A version it cannot read is
// taken as one that does not.
func capturePrintLeaks(version string) bool {
	major, minor, ok := parseVersion(version)
	if !ok {
		return false
	}
	return major == 3 && minor >= 2 && minor <= 5
}

// parseVersion reads the leading major.minor of what #{version} expands to:
// "3.5a", "3.4", or "next-3.6" on a development build.
func parseVersion(version string) (major, minor int, ok bool) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "next-")
	head, rest, found := strings.Cut(version, ".")
	if !found {
		return 0, 0, false
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	major, errMajor := strconv.Atoi(head)
	minor, errMinor := strconv.Atoi(rest[:digits])
	if errMajor != nil || errMinor != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// quoteControlPath writes path as one argument of a control command. tmux
// expands formats in the path save-buffer is given, so # is doubled.
func quoteControlPath(path string) string {
	path = strings.ReplaceAll(path, "#", "##")
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
