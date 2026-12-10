package refresh

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

const (
	fetchTimeout = 2 * time.Minute
	// fullEvery bounds how long a change that moves none of the cheap list's fields can stay unseen.
	fullEvery   = 15 * time.Minute
	spendBudget = 1250
	slowEvery   = 5 * time.Minute
	// checksSlowdown is how much longer the checks popup waits between polls under the throttle.
	checksSlowdown = 5
)

type Result struct {
	Others, Own []classify.Item
	Warnings    []string
	At          time.Time
	// Login is the user's login, the configured one or the one gh answered.
	Login string
	// Repos are the merge settings of every repo read this time, and Unreadable the PRs, as
	// owner/name#number, whose re-read keeps failing. Both are shared: callers read them only.
	Repos      map[string]github.RepoInfo
	Unreadable map[string]bool
}

type flight struct {
	done chan struct{}
	res  Result
	err  error
}

type Poller struct {
	rd  github.Reader
	run exec.Runner
	cfg prconfig.Config

	// work serialises a refresh and a targeted read, so a read of one PR never
	// lands before an older read of everything, nor under it.
	work      sync.Mutex
	fullEpoch time.Time
	nextFull  []time.Time

	mu       sync.Mutex
	login    string
	inflight *flight

	handled func(domain.PR) classify.Mark
	// last is the merged read of the last refresh that succeeded, which
	// Reclassify classifies again.
	last         []domain.PR
	lastWarnings []string
	lastRepos    map[string]github.RepoInfo
	lastUnread   map[string]bool
	hasLast      bool
	// targetWarns are what the last targeted read said about PRs it could
	// not read again; the next refresh replaces them.
	targetWarns []string

	// onWait is a test seam, called when a caller starts waiting on a running refresh.
	onWait func()
}

type Option func(*Poller)

// WithHandled supplies the handled marks. The Poller calls f from its own goroutines, so f must be
// safe for concurrent use: read an immutable snapshot such as prstate.Store.Handled returns.
func WithHandled(f func(domain.PR) classify.Mark) Option {
	return func(p *Poller) { p.handled = f }
}

func NewPoller(r github.Reader, run exec.Runner, cfg prconfig.Config, opts ...Option) *Poller {
	p := &Poller{rd: r, run: run, cfg: cfg, login: cfg.Login, nextFull: make([]time.Time, len(cfg.Repos))}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

func (p *Poller) Interval() time.Duration {
	if p.rd.Spent(time.Hour) > spendBudget {
		return slowEvery
	}
	return time.Duration(p.cfg.RefreshMinutes) * time.Minute
}

// ChecksEvery is d for the checks popup's poll: five times as long while the hour's GraphQL spend
// is over the budget, so the popup slows with the list.
func (p *Poller) ChecksEvery(d time.Duration) time.Duration {
	if p.rd.Spent(time.Hour) > spendBudget {
		return d * checksSlowdown
	}
	return d
}

// Checks reads one PR's checks through the poller's reader, so their point cost counts toward the
// spend that slows polling.
func (p *Poller) Checks(ctx context.Context, repo, id string) (github.CheckSet, error) {
	return p.rd.Checks(ctx, repo, id)
}

// Refresh coalesces: a call made while a refresh runs waits for it and returns its result, even
// when this call asked for a full read and the running one is not.
func (p *Poller) Refresh(ctx context.Context, now time.Time, full bool) (Result, error) {
	p.mu.Lock()
	if f := p.inflight; f != nil {
		p.mu.Unlock()
		if p.onWait != nil {
			p.onWait()
		}
		select {
		case <-f.done:
			return f.res, f.err
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	p.inflight = f
	p.mu.Unlock()

	p.work.Lock()
	f.res, f.err = p.refresh(ctx, now, full)
	p.work.Unlock()

	p.mu.Lock()
	p.inflight = nil
	p.mu.Unlock()
	close(f.done)
	return f.res, f.err
}

type outcome struct {
	res  github.Result
	err  error
	full bool
}

func (p *Poller) refresh(ctx context.Context, now time.Time, full bool) (Result, error) {
	login, err := p.resolveLogin(ctx)
	if err != nil {
		return Result{}, err
	}
	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	outs := make([]outcome, len(p.cfg.Repos))
	var wg sync.WaitGroup
	for i, repo := range p.cfg.Repos {
		known := !p.nextFull[i].IsZero()
		due := full || !known || !now.Before(p.nextFull[i])
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i] = p.readRepo(fctx, repo.Name, due, known && !full)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	var prs []domain.PR
	var warnings []string
	repos, unreadable := map[string]github.RepoInfo{}, map[string]bool{}
	var firstErr error
	failed := 0
	epoch := p.fullEpoch
	if full || epoch.IsZero() {
		epoch = now
	}
	for i, o := range outs {
		if o.err != nil {
			failed++
			err := &reasonError{prefix: p.cfg.Repos[i].Name, err: o.err}
			if firstErr == nil {
				firstErr = err
			}
			warnings = append(warnings, err.Error())
			continue
		}
		if o.full {
			deadline := epoch.Add(fullEvery * time.Duration(i+1) / time.Duration(len(outs)))
			if len(outs) == 1 {
				deadline = now.Add(fullEvery)
			} else if !now.Before(deadline) {
				deadline = now.Add(fullEvery - now.Sub(deadline)%fullEvery)
			}
			p.nextFull[i] = deadline
		}
		prs = append(prs, o.res.PRs...)
		warnings = append(warnings, o.res.Warnings...)
		name := p.cfg.Repos[i].Name
		repos[name] = o.res.Repo
		for _, n := range o.res.Unreadable {
			unreadable[name+"#"+strconv.Itoa(n)] = true
		}
	}
	if len(outs) > 0 && failed == len(outs) {
		return Result{}, firstErr
	}
	p.fullEpoch = epoch

	p.mu.Lock()
	p.last, p.lastWarnings, p.lastRepos, p.lastUnread, p.hasLast, p.targetWarns = prs, warnings, repos, unreadable, true, nil
	p.mu.Unlock()
	return p.classify(prs, login, warnings, repos, unreadable, now), nil
}

func (p *Poller) readRepo(ctx context.Context, repo string, full, allowFallback bool) outcome {
	if !full {
		res, err := p.rd.Update(ctx, repo)
		return outcome{res: res, err: err}
	}
	res, err := p.rd.Fetch(ctx, repo)
	if err == nil || !allowFallback || ctx.Err() != nil || errors.Is(err, github.ErrRateLimited) ||
		errors.Is(err, github.ErrOffline) || errors.Is(err, github.ErrNotAuthenticated) || errors.Is(err, github.ErrNotInstalled) {
		return outcome{res: res, err: err, full: true}
	}
	light, lightErr := p.rd.Update(ctx, repo)
	if lightErr != nil {
		return outcome{err: err}
	}
	light.Warnings = append([]string{(&reasonError{prefix: repo, err: err}).Error()}, light.Warnings...)
	return outcome{res: light}
}

// Reclassify classifies the last successful read again with the current
// rules, such as a handled mark saved since, without reading GitHub. ok is
// false before any refresh succeeded.
func (p *Poller) Reclassify(now time.Time) (Result, bool) {
	p.mu.Lock()
	prs, login, ok := p.last, p.login, p.hasLast
	warnings := append(slices.Clone(p.lastWarnings), p.targetWarns...)
	repos, unreadable := p.lastRepos, p.lastUnread
	p.mu.Unlock()
	if !ok {
		return Result{}, false
	}
	return p.classify(prs, login, warnings, repos, unreadable, now), true
}

// Reread reads these PRs again by node id and nothing else, and classifies the
// last refresh with them in place of what it held: a merged or closed one
// leaves, one that could not be read stays as it was, is named in the
// warnings and is unreadable until a read returns it. It waits for a refresh
// that is running, and fails before any refresh has succeeded, since there is
// nothing to update.
func (p *Poller) Reread(ctx context.Context, now time.Time, refs []github.Ref) (Result, error) {
	p.work.Lock()
	defer p.work.Unlock()
	p.mu.Lock()
	ok := p.hasLast
	p.mu.Unlock()
	if !ok {
		return Result{}, errors.New("nothing read yet")
	}
	fctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	fresh, warns, err := p.rd.FetchPRs(fctx, refs)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	type id struct {
		repo string
		n    int
	}
	read := map[id]domain.PR{}
	for _, pr := range fresh {
		read[id{pr.Repo, pr.Number}] = pr
	}
	asked := map[string]bool{}
	for _, ref := range refs {
		asked[ref.ID] = true
	}
	prs := make([]domain.PR, 0, len(p.last))
	unreadable := maps.Clone(p.lastUnread)
	for _, held := range p.last {
		pr, again := read[id{held.Repo, held.Number}]
		switch {
		case !again:
			prs = append(prs, held)
			if asked[held.ID] {
				unreadable[held.Repo+"#"+strconv.Itoa(held.Number)] = true
			}
		case pr.State == "" || pr.State == "OPEN":
			prs = append(prs, pr)
			delete(unreadable, held.Repo+"#"+strconv.Itoa(held.Number))
		}
	}
	p.last, p.lastUnread, p.targetWarns = prs, unreadable, slices.Clone(warns)
	return p.classify(prs, p.login, append(slices.Clone(p.lastWarnings), p.targetWarns...), p.lastRepos, unreadable, now), nil
}

func (p *Poller) classify(prs []domain.PR, login string, warnings []string, repos map[string]github.RepoInfo, unreadable map[string]bool, now time.Time) Result {
	rules := p.cfg.Rules()
	rules.Login = login
	rules.Handled = p.handled
	return Result{
		Others:     classify.Others(prs, rules),
		Own:        classify.Own(prs, rules),
		Warnings:   slices.Clone(warnings),
		At:         now,
		Login:      login,
		Repos:      repos,
		Unreadable: unreadable,
	}
}

func (p *Poller) resolveLogin(ctx context.Context) (string, error) {
	p.mu.Lock()
	login := p.login
	p.mu.Unlock()
	if login != "" {
		return login, nil
	}
	lctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	out, err := p.run.Run(lctx, "gh", "api", "user", "--jq", ".login")
	if err != nil {
		return "", &reasonError{prefix: "look up the GitHub login", err: err}
	}
	login = strings.TrimSpace(string(out))
	if login == "" {
		return "", errors.New("look up the GitHub login: gh returned none")
	}
	p.mu.Lock()
	p.login = login
	p.mu.Unlock()
	return login, nil
}

// reasonError says why gh failed by its sentinel or its own last line of
// stderr, never by the command line, whose GraphQL query would fill the
// banner and push the reason out of it.
type reasonError struct {
	prefix string
	err    error
}

func (e *reasonError) Error() string { return e.prefix + ": " + reason(e.err) }

func (e *reasonError) Unwrap() error { return e.err }

func reason(err error) string {
	for _, sentinel := range []error{github.ErrNotInstalled, github.ErrNotAuthenticated, github.ErrRateLimited, github.ErrOffline} {
		if errors.Is(err, sentinel) {
			return sentinel.Error()
		}
	}
	var ee *exec.Error
	if !errors.As(err, &ee) {
		return err.Error()
	}
	lines := strings.Split(strings.TrimSpace(ee.Stderr), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last
	}
	if ee.Name == "" {
		return ee.Err.Error()
	}
	return ee.Name + ": " + ee.Err.Error()
}
