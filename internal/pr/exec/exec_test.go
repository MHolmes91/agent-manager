package exec_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
)

func TestOS_FailureCarriesStderr(t *testing.T) {
	out, err := exec.OS{}.Run(context.Background(), "sh", "-c", "echo out; echo boom >&2; exit 3")
	if string(out) != "out\n" {
		t.Errorf("out = %q", out)
	}
	if err == nil || exec.Stderr(err) != "boom\n" || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, stderr = %q", err, exec.Stderr(err))
	}
}

func TestOS_MissingBinary(t *testing.T) {
	_, err := exec.OS{}.Run(context.Background(), "prr-no-such-binary")
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestFake_RecordsCallsAndScripts(t *testing.T) {
	boom := errors.New("boom")
	f := &exec.Fake{Script: []exec.Result{{Out: []byte("a")}, {Err: boom}}}
	out, err := f.Run(context.Background(), "gh", "api", "x")
	if string(out) != "a" || err != nil {
		t.Fatalf("first = %q, %v", out, err)
	}
	if _, err := f.Run(context.Background(), "gh", "pr"); !errors.Is(err, boom) {
		t.Fatalf("second err = %v", err)
	}
	if _, err := f.Run(context.Background(), "gh"); err == nil {
		t.Fatal("unscripted call should fail")
	}
	if len(f.Calls) != 3 || f.Calls[0].Name != "gh" || strings.Join(f.Calls[0].Args, " ") != "api x" {
		t.Errorf("calls = %+v", f.Calls)
	}
}

func TestOS_GrandchildHoldingPipeDoesNotHangAfterCancel(t *testing.T) {
	prev := exec.WaitDelay
	exec.WaitDelay = 200 * time.Millisecond
	defer func() { exec.WaitDelay = prev }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := exec.OS{}.Run(ctx, "sh", "-c", "sleep 3 & wait")
	if err == nil {
		t.Fatal("want an error after the context ended")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Run took %v, want it bounded by the wait delay", took)
	}
}

func TestOS_DefaultWaitDelay(t *testing.T) {
	if exec.WaitDelay != 5*time.Second {
		t.Errorf("default wait delay %v, want 5s", exec.WaitDelay)
	}
}

func TestOS_RunStdinFeedsChild(t *testing.T) {
	out, err := exec.OS{}.RunStdin(context.Background(), []byte("hello"), "cat")
	if err != nil || string(out) != "hello" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}
