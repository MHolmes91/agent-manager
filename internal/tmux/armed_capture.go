package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
)

// ArmedCapture reads one pane's screen through a forked tmux client, on a
// server where a control client's own capture cannot be used (see
// Control.PrintedCaptureLeaks), without making each read wait for a tmux
// process to start.
//
// A forked capture-pane costs what starting tmux costs, and a frame waits
// for it: on a slow machine that is most of the time between a key and its
// echo. So the client for the next read is started as soon as the last one
// has answered, with the capture queued behind a wait-for on a channel only
// this reader knows. A read then signals that channel over the control
// client, which is one line on a pipe already open, and takes what the
// waiting client prints. The capture is of the pane at that moment, by a
// client that is not a control client, so its text is freed and no other
// client is told anything.
type ArmedCapture struct {
	driver  *Driver
	control *Control
	id      string

	mu     sync.Mutex
	next   *armedClient
	closed bool
}

// armedClient is one tmux client, waiting on its channel or already done.
type armedClient struct {
	channel string
	end     context.CancelFunc
	out     bytes.Buffer
	done    chan struct{}
	err     error
}

var armedSeq atomic.Uint64

var errArmedCaptureClosed = errors.New("tmux capture-pane: the reader was closed")

// ArmCapture returns a reader for the agent pane of session id that is
// released over control. Nothing starts until the first Read.
func (d *Driver) ArmCapture(control *Control, id string) *ArmedCapture {
	return &ArmedCapture{driver: d, control: control, id: id}
}

// Read returns the pane's screen as a forked capture-pane -p -e prints it.
func (a *ArmedCapture) Read(ctx context.Context) (string, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return "", errArmedCaptureClosed
	}
	client := a.next
	a.next = nil
	a.mu.Unlock()
	if client == nil {
		// The first read, or one that came before the next client was
		// started: this one finds its channel already signaled when it gets
		// there, and the read costs what a plain forked capture costs.
		client = a.driver.startArmed(a.id)
	}
	if client == nil {
		return a.driver.CapturePaneContext(ctx, a.id)
	}
	if _, err := a.control.commandContext(ctx, "wait-for -S "+client.channel, 1); err != nil {
		go client.abandon(a.driver)
		return "", err
	}
	select {
	case <-client.done:
	case <-ctx.Done():
		// Signaled, so it is past its wait and ends on its own or here.
		client.end()
		return "", fmt.Errorf("tmux capture-pane: %w", ctx.Err())
	}
	client.end()
	go a.arm()
	if client.err != nil {
		// The session is gone, or the client was ended from outside while
		// it waited. A plain capture tells which, with tmux's own words.
		return a.driver.CapturePaneContext(ctx, a.id)
	}
	return client.out.String(), nil
}

// arm starts the client the next Read will release.
func (a *ArmedCapture) arm() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.next != nil {
		return
	}
	a.next = a.driver.startArmed(a.id)
}

// Close lets the waiting client go. It is safe from another goroutine than
// the one reading, and before the control client is closed.
func (a *ArmedCapture) Close(ctx context.Context) {
	a.mu.Lock()
	a.closed = true
	client := a.next
	a.next = nil
	a.mu.Unlock()
	if client == nil {
		return
	}
	if _, err := a.control.commandContext(ctx, "wait-for -S "+client.channel, 1); err != nil {
		client.abandon(a.driver)
		return
	}
	select {
	case <-client.done:
	case <-ctx.Done():
	}
	client.end()
}

// startArmed starts a client that waits on a channel of its own and then
// captures the pane. It is started outside the gate: it is not a control
// client and nothing it does is told to one, and a gate held while it waits
// would hold every attach behind it. Nil means it could not be started.
func (d *Driver) startArmed(id string) *armedClient {
	ctx, end := context.WithCancel(context.Background())
	client := &armedClient{
		channel: fmt.Sprintf("am_read_%d_%d", os.Getpid(), armedSeq.Add(1)),
		end:     end,
		done:    make(chan struct{}),
	}
	cmd := d.commandContext(ctx, listArgs(commandList([]string{"wait-for", client.channel}, captureCommand(id, 0)))...)
	configureBoundedCommand(cmd)
	endWithManager(cmd)
	cmd.Stdout = &client.out
	if err := cmd.Start(); err != nil {
		end()
		return nil
	}
	go func() {
		client.err = cmd.Wait()
		close(client.done)
	}()
	return client
}

// abandon ends a client nobody will read. Signaled, it captures once and
// exits; killed while it waits, the server would keep its place in the
// queue until the server itself exits. The control client that would have
// signaled it is gone or busy, so a forked client does.
func (c *armedClient) abandon(d *Driver) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()
	if _, err := d.runContext(ctx, "wait-for", "-S", c.channel); err == nil {
		select {
		case <-c.done:
		case <-ctx.Done():
		}
	}
	c.end()
}
