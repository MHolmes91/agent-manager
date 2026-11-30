package tmux

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/testenv"
)

// openThenCancel starts an open against the stub, waits for its client to
// be running, and cancels it there: a client that is still attaching. It
// returns the open's result and the instant of the cancel.
func openThenCancel(t *testing.T, driver *Driver, calls, id string) (<-chan error, time.Time) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opened := make(chan error, 1)
	go func() {
		_, err := driver.OpenControlContext(ctx, id)
		opened <- err
	}()
	waitForCall(t, calls, "attach")
	canceled := time.Now()
	cancel()
	return opened, canceled
}

// canceledAfter waits for a canceled open to return and reports how long
// after the cancel it did.
func canceledAfter(t *testing.T, opened <-chan error, canceled time.Time) time.Duration {
	t.Helper()
	select {
	case err := <-opened:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("OpenControlContext error = %v, want context.Canceled", err)
		}
	case <-time.After(attachGrace + 2*time.Second):
		t.Fatal("a canceled open did not return")
	}
	return time.Since(canceled)
}

// tmux before 3.7 dies, with every session on it, when a control client is
// lost between its identify messages, so a canceled open may not kill a
// client that tmux has not greeted yet.
func TestOpenControlCanceledWhileAttachingWaitsForTheGreeting(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver, calls, release := stubTmux(t)
	opened, canceled := openThenCancel(t, driver, calls, "first")
	select {
	case err := <-opened:
		t.Fatalf("a canceled open left while its client was still attaching: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release("greet")
	if waited := canceledAfter(t, opened, canceled); waited >= attachGrace {
		t.Fatalf("a canceled open left %v after the cancel: on its timer, not on the greeting", waited)
	}
	if got, want := readCalls(t, calls), []string{"attach", "greeted"}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("tmux calls = %q, want them to start %q", got, want)
	}
}

// A server that has hung greets nobody. Its client is given attachGrace and
// then killed, so a watcher being closed is not held by that server.
func TestOpenControlCanceledGivesUpOnAClientThatIsNeverGreeted(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver, calls, _ := stubTmux(t)
	opened, canceled := openThenCancel(t, driver, calls, "first")
	if waited := canceledAfter(t, opened, canceled); waited < attachGrace {
		t.Fatalf("a canceled open gave its client %v to attach, want %v", waited, attachGrace)
	}
	if got, want := readCalls(t, calls), []string{"attach"}; !slices.Equal(got, want) {
		t.Fatalf("tmux calls = %q, want %q", got, want)
	}
}

// A client whose session has just ended exits without a greeting. Everything
// else that talks to tmux waits behind the open's exclusive gate, so the
// open leaves with the client and not at the end of attachGrace.
func TestOpenControlCanceledLeavesWhenItsClientExits(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	driver, calls, release := stubTmux(t)
	opened, canceled := openThenCancel(t, driver, calls, "unanswered")
	release("greet")
	if waited := canceledAfter(t, opened, canceled); waited >= attachGrace {
		t.Fatalf("a canceled open left %v after the cancel: on its timer, not when its client exited", waited)
	}
	if got, want := readCalls(t, calls), []string{"attach"}; !slices.Equal(got, want) {
		t.Fatalf("tmux calls = %q, want %q", got, want)
	}
}
