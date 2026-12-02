package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	osexec "os/exec"
	"strings"
	"sync"
	"time"
)

type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// StdinRunner is a Runner that can also feed the child's stdin, for payloads that must not reach argv.
type StdinRunner interface {
	Runner
	RunStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

type Error struct {
	Name   string
	Args   []string
	Stderr string
	Err    error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Name+" "+strings.Join(e.Args, " ")) + ": " + e.Err.Error()
	msg = strings.TrimPrefix(msg, ": ")
	if s := strings.TrimSpace(e.Stderr); s != "" {
		msg += ": " + s
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

func Stderr(err error) string {
	var ee *Error
	if errors.As(err, &ee) {
		return ee.Stderr
	}
	return ""
}

// WaitDelay bounds how long Run waits for a child's pipes after the context ends.
var WaitDelay = 5 * time.Second

type OS struct{}

func (o OS) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return o.RunStdin(ctx, nil, name, args...)
}

func (OS) RunStdin(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := osexec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = WaitDelay
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), &Error{Name: name, Args: args, Stderr: stderr.String(), Err: err}
	}
	return stdout.Bytes(), nil
}

type Call struct {
	Name  string
	Args  []string
	Stdin []byte
}

type Result struct {
	Out []byte
	Err error
}

func Failure(stderr string) error {
	return &Error{Stderr: stderr, Err: errors.New("exit status 1")}
}

type Fake struct {
	mu      sync.Mutex
	Calls   []Call
	Script  []Result
	Handler func(name string, args []string) ([]byte, error)
}

func (f *Fake) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return f.RunStdin(ctx, nil, name, args...)
}

func (f *Fake) RunStdin(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, Call{Name: name, Args: append([]string(nil), args...), Stdin: append([]byte(nil), stdin...)})
	if f.Handler != nil {
		return f.Handler(name, args)
	}
	if len(f.Script) == 0 {
		return nil, fmt.Errorf("exec.Fake: unscripted call %d: %s %s", len(f.Calls), name, strings.Join(args, " "))
	}
	r := f.Script[0]
	f.Script = f.Script[1:]
	return r.Out, r.Err
}
