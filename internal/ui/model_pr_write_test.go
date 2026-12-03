package ui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
)

var (
	prNoQueue  = github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "squash", Allowed: []string{"squash"}}
	prHasQueue = github.RepoInfo{MergeQueue: true, DefaultBranch: "main", DefaultMergeMethod: "squash", Allowed: []string{"squash"}}
)

// prWriteReader stands in for GitHub's reads: the list answers with the
// rows it was given and a targeted read with what read returns, by default
// the same PRs again.
type prWriteReader struct {
	mu   sync.Mutex
	prs  []domain.PR
	info github.RepoInfo
	refs [][]github.Ref
	read func(refs []github.Ref) ([]domain.PR, []string, error)
	// onRead runs as a targeted read starts.
	onRead func()
	// checks answers a checks read; asks records each one as repo and node id.
	checks func(repo, id string) (github.CheckSet, error)
	asks   []string
	spent  int
}

func (r *prWriteReader) Fetch(context.Context, string) (github.Result, error) {
	return github.Result{PRs: r.prs, Repo: r.info}, nil
}

func (r *prWriteReader) Update(ctx context.Context, repo string) (github.Result, error) {
	return r.Fetch(ctx, repo)
}
func (r *prWriteReader) Spent(time.Duration) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.spent
}
func (r *prWriteReader) OpenInBrowser(context.Context, string, int) error { return nil }

func (r *prWriteReader) Checks(_ context.Context, repo, id string) (github.CheckSet, error) {
	r.mu.Lock()
	r.asks = append(r.asks, repo+" "+id)
	read := r.checks
	r.mu.Unlock()
	if read == nil {
		return github.CheckSet{}, errors.New("no checks scripted")
	}
	return read(repo, id)
}

func (r *prWriteReader) FetchPRs(_ context.Context, refs []github.Ref) ([]domain.PR, []string, error) {
	r.mu.Lock()
	r.refs = append(r.refs, slices.Clone(refs))
	read, onRead := r.read, r.onRead
	r.mu.Unlock()
	if onRead != nil {
		onRead()
	}
	if read != nil {
		return read(refs)
	}
	var out []domain.PR
	for _, ref := range refs {
		for _, p := range r.prs {
			if p.ID == ref.ID {
				out = append(out, p)
			}
		}
	}
	return out, nil, nil
}

func (r *prWriteReader) reads() [][]github.Ref {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.refs)
}

type prWriteRig struct {
	t     *testing.T
	m     *Model
	fake  *exec.Fake
	rd    *prWriteReader
	ticks []time.Duration
	// fail makes a call whose argv contains the text fail.
	fail map[string]error
	mu   sync.Mutex
}

var prWriteArgv = []string{"gh api --method POST repos/", "gh pr merge ", "gh pr close ", "gh run rerun "}

// newPrWriteRig is the PR view over a poller that read the rows of
// prWriteResult through rd, with every runner call scripted: a call that is
// not a GitHub write fails the test.
func newPrWriteRig(t *testing.T, info github.RepoInfo, mod func(*refresh.Result)) *prWriteRig {
	t.Helper()
	rig := &prWriteRig{t: t, fail: map[string]error{}}
	rig.fake = &exec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		line := name + " " + strings.Join(args, " ")
		if !slices.ContainsFunc(prWriteArgv, func(p string) bool { return strings.HasPrefix(line, p) }) {
			t.Errorf("unscripted runner call: %s", line)
			return nil, errors.New("unscripted")
		}
		rig.mu.Lock()
		defer rig.mu.Unlock()
		for text, err := range rig.fail {
			if strings.Contains(line, text) {
				return nil, err
			}
		}
		return nil, nil
	}}
	oldRunner, oldTick, oldClock := prNewRunner, prTick, prClockTick
	prNewRunner = func() exec.Runner { return rig.fake }
	prTick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		rig.ticks = append(rig.ticks, d)
		return func() tea.Msg { return fn(time.Time{}) }
	}
	prClockTick = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil }
	t.Cleanup(func() { prNewRunner, prTick, prClockTick = oldRunner, oldTick, oldClock })

	cfg := prWriteCfg
	cfg.Repos = []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web", ShowAll: true}}
	res := prWriteResult()
	if mod != nil {
		mod(&res)
	}
	rig.rd = &prWriteReader{info: info}
	for _, it := range append(append([]classify.Item(nil), res.Others...), res.Own...) {
		rig.rd.prs = append(rig.rd.prs, it.PR)
	}
	poller := refresh.NewPoller(rig.rd, rig.fake, cfg)
	polled, err := poller.Refresh(context.Background(), time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	rig.m = prWriteModelWith(t, func(r *refresh.Result) { *r = polled })
	pr := &rig.m.workspace.pr
	pr.cfg, pr.poller = cfg, poller
	return rig
}

func (r *prWriteRig) argv() []string {
	var out []string
	for _, c := range r.fake.Calls {
		out = append(out, c.Name+" "+strings.Join(c.Args, " "))
	}
	return out
}

func (r *prWriteRig) press(keys ...string) tea.Cmd {
	r.t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		_, cmd = r.m.handleKey(runeKey(k))
	}
	return cmd
}

// confirm opens the key's card on the row and presses y.
func (r *prWriteRig) confirm(view string, number int, key string) tea.Cmd {
	r.t.Helper()
	prGoTo(r.t, r.m, view, number)
	r.press(key)
	prCard(r.t, r.m)
	return r.press("y")
}

// pump runs cmd and hands every message to the model, the commands they
// return too; every tick answers at once.
func (r *prWriteRig) pump(cmd tea.Cmd) {
	r.t.Helper()
	for _, msg := range prRunAll(cmd) {
		if msg == nil {
			continue
		}
		_, next := r.m.handleMsg(msg)
		r.pump(next)
	}
}

func (r *prWriteRig) rows() map[int]bool {
	out := map[int]bool{}
	for _, v := range []list.View{list.Others, list.Own} {
		for n := 100; n < 300; n++ {
			if _, _, ok := r.m.workspace.pr.list.Find(v, "acme/web#"+strconv.Itoa(n)); ok {
				out[n] = true
			}
		}
	}
	return out
}

func prHasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) })
}

func prReadsOf(r *prWriteRig) []string {
	var out []string
	for _, refs := range r.rd.reads() {
		var ids []string
		for _, ref := range refs {
			ids = append(ids, ref.ID)
		}
		out = append(out, strings.Join(ids, ","))
	}
	return out
}

func TestApproveFlowFromKeyToDoneText(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	prGoTo(t, rig.m, "1", 101)
	rig.press("a")
	if text := prCardText(t, rig.m); !strings.Contains(text, "approve acme/web#101 at abcdef0") {
		t.Fatalf("card %q", text)
	}
	cmd := rig.press("y")
	if got := prStatus(rig.m); got != "approving acme/web#101..." {
		t.Fatalf("busy status %q", got)
	}
	if !strings.Contains(prFrameText(rig.m), "approving") {
		t.Fatalf("the row shows no busy verb:\n%s", prFrameText(rig.m))
	}
	if len(rig.argv()) != 0 {
		t.Fatalf("a call ran before the command did: %v", rig.argv())
	}
	rig.pump(cmd)
	want := "gh api --method POST repos/acme/web/pulls/101/reviews -f event=APPROVE -f commit_id=" + prWriteHead
	if got := rig.argv(); len(got) != 1 || got[0] != want {
		t.Fatalf("calls %v, want [%s]", got, want)
	}
	if got := prStatus(rig.m); got != "approved acme/web#101" {
		t.Fatalf("done status %q", got)
	}
	if strings.Contains(prFrameText(rig.m), "approving") || len(rig.m.workspace.pr.busy) != 0 {
		t.Fatalf("the row is still busy after the write")
	}
}

func TestRequestChangesUsesTheConfiguredBody(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.m.workspace.pr.cfg.Prompts = map[string]string{"request_changes": "Please fix {title} ({number})"}
	cmd := rig.confirm("1", 101, "C")
	if got := prStatus(rig.m); got != "requesting changes on acme/web#101..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	calls := rig.fake.Calls
	if len(calls) != 1 || strings.Join(calls[0].Args, " ") != "api --method POST repos/acme/web/pulls/101/reviews --input -" {
		t.Fatalf("calls %v", rig.argv())
	}
	for _, want := range []string{`"event":"REQUEST_CHANGES"`, `"commit_id":"` + prWriteHead + `"`, `"body":"Please fix PR 101 (101)"`} {
		if !strings.Contains(string(calls[0].Stdin), want) {
			t.Errorf("stdin %s lacks %s", calls[0].Stdin, want)
		}
	}
	if got := prStatus(rig.m); got != "changes requested on acme/web#101" {
		t.Fatalf("done status %q", got)
	}
}

func TestReRequestFlow(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	prGoTo(t, rig.m, "2", 201)
	rig.press("R")
	prCard(t, rig.m)
	cmd := rig.press("y")
	if got := prStatus(rig.m); got != "requesting review on acme/web#201..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	want := "gh api --method POST repos/acme/web/pulls/201/requested_reviewers -f reviewers[]=alice"
	if got := rig.argv(); len(got) != 1 || got[0] != want {
		t.Fatalf("calls %v, want [%s]", got, want)
	}
	if got := prStatus(rig.m); got != "review requested on acme/web#201" {
		t.Fatalf("done status %q", got)
	}
}

func TestMergeFlowPassesMatchHeadCommit(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	cmd := rig.confirm("1", 103, "m")
	if got := prStatus(rig.m); got != "merging acme/web#103..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	got := rig.argv()
	want := "gh pr merge 103 --repo acme/web --match-head-commit " + prWriteHead + " --squash"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("calls %v, want [%s]", got, want)
	}
	for _, bad := range []string{"--admin", "--delete-branch", " -d"} {
		if strings.Contains(got[0], bad) {
			t.Errorf("the merge carries %s", bad)
		}
	}
	if got := prStatus(rig.m); got != "merge requested for acme/web#103" {
		t.Fatalf("done status %q", got)
	}
}

func TestRerunFlow(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	cmd := rig.confirm("1", 101, "f")
	if got := prStatus(rig.m); got != "re-running failed checks on acme/web#101..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	want := []string{"gh run rerun 7 --failed --repo acme/web", "gh run rerun 8 --failed --repo acme/web"}
	if got := rig.argv(); !slices.Equal(got, want) {
		t.Fatalf("calls %v, want %v", got, want)
	}
	if got := prStatus(rig.m); got != "re-run requested on acme/web#101" {
		t.Fatalf("done status %q", got)
	}
}

func TestCloseFlow(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	cmd := rig.confirm("1", 103, "x")
	if got := prStatus(rig.m); got != "closing acme/web#103..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	if got := rig.argv(); !slices.Equal(got, []string{"gh pr close 103 --repo acme/web"}) {
		t.Fatalf("calls %v", got)
	}
	if got := prStatus(rig.m); got != "closed acme/web#103" {
		t.Fatalf("done status %q", got)
	}
}

func TestMergeWithRerunOffTheQueueNeverMerges(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	prGoTo(t, rig.m, "1", 101)
	rig.press("m")
	prCard(t, rig.m)
	cmd := rig.press("f")
	if len(rig.m.surfaces) != 0 {
		t.Fatalf("f left the card open")
	}
	if got := prStatus(rig.m); got != "re-running 2 runs on acme/web#101..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	for _, line := range rig.argv() {
		if strings.Contains(line, "pr merge") {
			t.Fatalf("a merge ran off the merge queue: %v", rig.argv())
		}
	}
	if got := rig.argv(); len(got) != 2 || !strings.HasPrefix(got[0], "gh run rerun 7 --failed") {
		t.Fatalf("calls %v, want the two re-runs only", got)
	}
	if got := prStatus(rig.m); got != "re-running 2 runs on acme/web#101; merge again when they pass" {
		t.Fatalf("done status %q", got)
	}
}

func TestMergeWithRerunOnTheQueueRerunsThenMerges(t *testing.T) {
	rig := newPrWriteRig(t, prHasQueue, nil)
	prGoTo(t, rig.m, "1", 101)
	rig.press("m")
	prCard(t, rig.m)
	cmd := rig.press("f")
	if got := prStatus(rig.m); got != "re-running checks, then merging acme/web#101..." {
		t.Fatalf("busy status %q", got)
	}
	rig.pump(cmd)
	got := rig.argv()
	if len(got) != 3 || !strings.HasPrefix(got[0], "gh run rerun 7 ") || !strings.HasPrefix(got[1], "gh run rerun 8 ") ||
		!strings.HasPrefix(got[2], "gh pr merge 101 --repo acme/web --match-head-commit "+prWriteHead) {
		t.Fatalf("calls %v, want both re-runs, then the pinned merge", got)
	}
	if got := prStatus(rig.m); got != "merge requested for acme/web#101" {
		t.Fatalf("done status %q", got)
	}
}

func TestARerunErrorOnTheQueueNeverMerges(t *testing.T) {
	rig := newPrWriteRig(t, prHasQueue, nil)
	rig.fail["run rerun 7"] = exec.Failure("boom\nsecond line")
	prGoTo(t, rig.m, "1", 101)
	rig.press("m")
	cmd := rig.press("f")
	rig.pump(cmd)
	for _, line := range rig.argv() {
		if strings.Contains(line, "pr merge") {
			t.Fatalf("a merge followed a failed re-run: %v", rig.argv())
		}
	}
	if got := prStatus(rig.m); got != "error: merge: re-run failed, not merged: re-run: run 7: boom" {
		t.Fatalf("status %q", got)
	}
	if reads := prReadsOf(rig); len(reads) != 1 {
		t.Fatalf("reads %v, want one after a failed write", reads)
	}
}

func TestAPlainMergeNeverReRuns(t *testing.T) {
	rig := newPrWriteRig(t, prHasQueue, nil)
	rig.pump(rig.confirm("1", 101, "m"))
	for _, line := range rig.argv() {
		if strings.Contains(line, "run rerun") {
			t.Fatalf("a plain merge re-ran checks: %v", rig.argv())
		}
	}
}

func TestWriteErrorShowsErrorAndReReadsOnce(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.fail["event=APPROVE"] = exec.Failure("HTTP 422: nope\nsecond line")
	rig.pump(rig.confirm("1", 101, "a"))
	if got := prStatus(rig.m); got != "error: approve: HTTP 422: nope" {
		t.Fatalf("status %q", got)
	}
	if reads := prReadsOf(rig); len(reads) != 1 || len(rig.ticks) != 0 {
		t.Fatalf("reads %v, ticks %v, want one read and no follow-up", reads, rig.ticks)
	}
	if len(rig.argv()) != 1 {
		t.Fatalf("the failed write was sent again: %v", rig.argv())
	}
}

func TestTargetedReadsFollowAWriteAtZeroAndThreeSeconds(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	var clock []int
	rig.rd.onRead = func() { clock = append(clock, rig.m.workspace.pr.inflight) }
	rig.pump(rig.confirm("1", 101, "a"))
	if reads := prReadsOf(rig); len(reads) != 2 || reads[0] != "PR_acme/web#101" || reads[1] != "PR_acme/web#101" {
		t.Fatalf("reads %v, want the row's node id twice", reads)
	}
	if !slices.Equal(rig.ticks, []time.Duration{3 * time.Second}) {
		t.Fatalf("ticks %v, want one at 3s", rig.ticks)
	}
	if !slices.Equal(clock, []int{0, 0}) {
		t.Fatalf("the clock was on during a re-read after a write: %v", clock)
	}
	if got := prStatus(rig.m); got != "approved acme/web#101" {
		t.Fatalf("a re-read changed the done text: %q", got)
	}
}

func TestAMergedPRLeavesTheList(t *testing.T) {
	for _, c := range []struct{ key, state string }{{"x", "CLOSED"}, {"m", "MERGED"}} {
		rig := newPrWriteRig(t, prNoQueue, nil)
		rig.rd.read = func(refs []github.Ref) ([]domain.PR, []string, error) {
			var out []domain.PR
			for _, p := range rig.rd.prs {
				if p.ID == refs[0].ID {
					p.State = c.state
					out = append(out, p)
				}
			}
			return out, nil, nil
		}
		if !rig.rows()[103] {
			t.Fatalf("test setup: #103 is not listed")
		}
		rig.pump(rig.confirm("1", 103, c.key))
		rows := rig.rows()
		if rows[103] || !rows[101] || !rows[201] {
			t.Errorf("%s: rows %v, want #103 gone and the rest kept", c.state, rows)
		}
	}
}

func TestAWarningForAnUnreadPRIsShownAndKeepsTheRow(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.rd.read = func([]github.Ref) ([]domain.PR, []string, error) {
		return nil, []string{"acme/web#101: not re-read: gone"}, nil
	}
	rig.pump(rig.confirm("1", 101, "a"))
	if !rig.rows()[101] {
		t.Fatal("an unread PR left the list")
	}
	if frame := prFrameText(rig.m); !strings.Contains(frame, "acme/web#101: not re-read: gone") {
		t.Fatalf("the warning is not shown:\n%s", frame)
	}
	rig.press("a")
	if want := "could not re-read acme/web#101: writes on it wait for a read"; prStatus(rig.m) != want || len(rig.m.surfaces) != 0 {
		t.Fatalf("a write on the unread PR: status %q, %d surfaces; want %q", prStatus(rig.m), len(rig.m.surfaces), want)
	}
}

func TestAFailedStrictReReadMarksTheDataStaleUntilAReadLands(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.rd.read = func([]github.Ref) ([]domain.PR, []string, error) { return nil, nil, errors.New("offline") }
	rig.pump(rig.confirm("1", 101, "a"))
	if !rig.m.workspace.pr.banner.Stale {
		t.Fatalf("a failed re-read after a write left the data fresh: %+v", rig.m.workspace.pr.banner)
	}
	prGoTo(t, rig.m, "1", 103)
	rig.press("x")
	if got := prStatus(rig.m); got != prStaleWrite || len(rig.m.surfaces) != 0 {
		t.Fatalf("a write on stale data: status %q, %d surfaces", got, len(rig.m.surfaces))
	}
	res := prWriteResult()
	prFetchAgain(rig.m, res)
	rig.press("x")
	prCard(t, rig.m)
}

func TestNoWriteWithoutY(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	cases := []struct {
		view   string
		number int
		key    string
	}{{"1", 101, "a"}, {"1", 101, "C"}, {"2", 201, "R"}, {"1", 101, "m"}, {"1", 101, "f"}, {"1", 103, "x"}}
	for _, c := range cases {
		for _, away := range []string{"enter", "space", "o", "n", "esc", "t", "b", "Y", "q", "tab"} {
			prGoTo(t, rig.m, c.view, c.number)
			rig.press(c.key)
			if _, ok := surfaceOf[*prConfirmSurface](rig.m); !ok {
				t.Fatalf("%s: no card", c.key)
			}
			if away == "enter" || away == "esc" || away == "tab" || away == "space" {
				rig.m.handleKey(key(away))
			} else {
				rig.press(away)
			}
			for len(rig.m.surfaces) > 0 {
				rig.m.handleKey(key("esc"))
			}
		}
	}
	rig.press("y")
	if len(rig.argv()) != 0 {
		t.Fatalf("a write ran without y: %v", rig.argv())
	}
	for _, read := range rig.rd.reads() {
		if len(read) != 1 {
			t.Fatalf("read %v", read)
		}
	}
}

func TestReadOnlyNeverCallsTheRunner(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.m.workspace.pr.cfg.ReadOnly = true
	for _, c := range []struct {
		view   string
		number int
	}{{"1", 101}, {"2", 201}} {
		prGoTo(t, rig.m, c.view, c.number)
		for _, k := range []string{"a", "C", "R", "m", "f", "x", "y"} {
			_, cmd := rig.m.handleKey(runeKey(k))
			if cmd != nil || len(rig.m.surfaces) != 0 || prStatus(rig.m) != "" {
				t.Errorf("view %s key %s under read_only: cmd %t, %d surfaces, status %q", c.view, k, cmd != nil, len(rig.m.surfaces), prStatus(rig.m))
			}
		}
		w, _ := prGate("x", prRowState{View: list.Others, Row: true, Item: rig.m.prRowState().Item, Open: true})
		if cmd := rig.m.prRunWrite(w); cmd != nil {
			t.Errorf("the executor ran under read_only")
		}
	}
	if len(rig.argv()) != 0 || len(rig.rd.reads()) != 0 {
		t.Fatalf("read_only reached the runner: %v %v", rig.argv(), rig.rd.reads())
	}
}

func TestUnscriptedRunnerCallFailsTheTest(t *testing.T) {
	m := prWriteModel(t)
	prGoTo(t, m, "1", 101)
	m.handleKey(runeKey("a"))
	_, cmd := m.handleKey(runeKey("y"))
	if cmd == nil {
		t.Fatal("y started nothing")
	}
	defer func() {
		got := recover()
		if got == nil || !strings.Contains(toString(got), "production runner: gh api --method POST repos/acme/web/pulls/101/reviews") {
			t.Fatalf("recovered %v, want the guard runner naming the write", got)
		}
	}()
	cmd()
	t.Fatal("a write reached a runner that was not scripted and the test did not fail")
}

func toString(v any) string {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	s, _ := v.(string)
	return s
}

func TestLeavingTheViewMidWriteDoesNotRefireOrCorrupt(t *testing.T) {
	t.Run("a success is dropped silently", func(t *testing.T) {
		rig := newPrWriteRig(t, prNoQueue, nil)
		cmd := rig.confirm("1", 101, "a")
		rig.m.handleKey(key("esc"))
		if rig.m.workspace.pr.on {
			t.Fatal("test setup: esc did not leave the view")
		}
		rig.pump(cmd)
		if len(rig.argv()) != 1 || len(rig.rd.reads()) != 0 || len(rig.ticks) != 0 || len(rig.m.workspace.pr.busy) != 0 {
			t.Fatalf("calls %v, reads %v, ticks %v, busy %v", rig.argv(), rig.rd.reads(), rig.ticks, rig.m.workspace.pr.busy)
		}
		rig.m.handleKey(prToggleKey(rig.m))
		if got := prStatus(rig.m); got != "" || len(rig.argv()) != 1 {
			t.Fatalf("on re-entry status %q, calls %v", got, rig.argv())
		}
	})
	t.Run("an error is said on the next entry, once", func(t *testing.T) {
		rig := newPrWriteRig(t, prNoQueue, nil)
		rig.fail["event=APPROVE"] = exec.Failure("HTTP 403: nope")
		cmd := rig.confirm("1", 101, "a")
		rig.m.handleKey(key("esc"))
		rig.pump(cmd)
		rig.m.handleKey(prToggleKey(rig.m))
		if got := prStatus(rig.m); got != "error: approve: HTTP 403: nope" {
			t.Fatalf("status on re-entry %q", got)
		}
		rig.m.handleKey(key("esc"))
		rig.m.handleKey(prToggleKey(rig.m))
		if got := prStatus(rig.m); got != "" || len(rig.argv()) != 1 {
			t.Fatalf("the error came back or the write was sent again: %q %v", got, rig.argv())
		}
	})
	t.Run("quitting starts no read and no tick", func(t *testing.T) {
		rig := newPrWriteRig(t, prNoQueue, nil)
		cmd := rig.confirm("1", 101, "a")
		rig.m.effects.Quitting = true
		rig.pump(cmd)
		if len(rig.argv()) != 1 || len(rig.rd.reads()) != 0 || len(rig.ticks) != 0 {
			t.Fatalf("calls %v, reads %v, ticks %v", rig.argv(), rig.rd.reads(), rig.ticks)
		}
	})
	t.Run("a result of an earlier visit does not say its done text", func(t *testing.T) {
		rig := newPrWriteRig(t, prNoQueue, nil)
		cmd := rig.confirm("1", 101, "a")
		rig.m.handleKey(key("esc"))
		rig.m.handleKey(prToggleKey(rig.m))
		rig.pump(cmd)
		if got := prStatus(rig.m); got == "approved acme/web#101" || len(rig.argv()) != 1 || len(rig.m.workspace.pr.busy) != 0 {
			t.Fatalf("status %q, calls %v, busy %v", got, rig.argv(), rig.m.workspace.pr.busy)
		}
	})
}

func TestAWriteOnABusyRowIsRefused(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	cmd := rig.confirm("1", 101, "a")
	busy := prStatus(rig.m)
	for _, k := range []string{"a", "C", "m", "f", "x", "y"} {
		_, extra := rig.m.handleKey(runeKey(k))
		if extra != nil || len(rig.m.surfaces) != 0 || prStatus(rig.m) != busy {
			t.Errorf("%s on a busy row: cmd %t, %d surfaces, status %q", k, extra != nil, len(rig.m.surfaces), prStatus(rig.m))
		}
	}
	for _, pair := range prTierPairs(rig.m.prTiers()) {
		if slices.Contains([]string{"a", "C", "R", "m", "f", "x"}, pair[0]) {
			t.Errorf("the footer offers %v on a busy row", pair)
		}
	}
	w, _ := prGate("a", prRowState{View: list.Others, Row: true, Item: rig.m.prRowState().Item, Open: true})
	if second := rig.m.prRunWrite(w); second != nil {
		t.Error("the executor started a second write on a busy row")
	}
	rig.pump(cmd)
	if got := rig.argv(); len(got) != 1 {
		t.Fatalf("calls %v, want one", got)
	}
	prGoTo(t, rig.m, "1", 101)
	rig.press("x")
	prCard(t, rig.m)
}

func TestHeadPinOnEveryWriteArgv(t *testing.T) {
	const moved = "1111111111111111"
	for _, c := range []struct {
		key, view string
		number    int
		pinned    func(rig *prWriteRig) bool
	}{
		{"a", "1", 101, func(r *prWriteRig) bool { return strings.Contains(r.argv()[0], "commit_id="+moved) }},
		{"C", "1", 101, func(r *prWriteRig) bool {
			return strings.Contains(string(r.fake.Calls[0].Stdin), `"commit_id":"`+moved+`"`)
		}},
		{"m", "1", 103, func(r *prWriteRig) bool { return strings.Contains(r.argv()[0], "--match-head-commit "+moved) }},
	} {
		rig := newPrWriteRig(t, prNoQueue, nil)
		prGoTo(t, rig.m, c.view, c.number)
		w, why := prGate(c.key, rig.m.prRowState())
		if why != "" {
			t.Fatalf("%s: %s", c.key, why)
		}
		w.Head = moved
		rig.pump(rig.m.prRunWrite(w))
		if len(rig.argv()) != 1 || !c.pinned(rig) {
			t.Errorf("%s: calls %v, want the captured head %s", c.key, rig.argv(), moved)
		}
	}
}

func TestWriteTextsAreSanitised(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.fail["event=APPROVE"] = exec.Failure("HTTP 422\x1b[31m red\x1b]0;title\x07 tab\there\rcarriage\nsecond line")
	rig.pump(rig.confirm("1", 101, "a"))
	got := prStatus(rig.m)
	if prHasControl(got) || strings.Contains(got, "second line") || !strings.HasPrefix(got, "error: approve: HTTP 422") {
		t.Fatalf("status %q", got)
	}
	rig = newPrWriteRig(t, prNoQueue, nil)
	rig.fail["event=APPROVE"] = errors.New("plain\x1b[2J\r\nsecond")
	rig.pump(rig.confirm("1", 101, "a"))
	if got := prStatus(rig.m); prHasControl(got) || strings.Contains(got, "second") {
		t.Fatalf("status %q", got)
	}
}

func TestWriteKeysSayPrrsGateTextWhenTheKeyIsHidden(t *testing.T) {
	stale := func(m *Model) { m.workspace.pr.banner.Stale = true }
	cases := []struct {
		name      string
		view      string
		number    int
		key       string
		setup     func(m *Model)
		mod       func(r *refresh.Result)
		want      string
		wantsCard bool
	}{
		{name: "approve in my view", view: "2", number: 201, key: "a", want: "approve is for others' PRs"},
		{name: "request changes in my view", view: "2", number: 201, key: "C", want: "request changes is for others' PRs"},
		{name: "re-request in others' view", view: "1", number: 101, key: "R", want: "re-request is for my PRs"},
		{name: "re-request on a draft", view: "2", number: 202, key: "R", want: "draft: not available"},
		{name: "merge on a draft", view: "1", number: 102, key: "m", want: "draft: not available"},
		{name: "re-run with no failed checks", view: "1", number: 103, key: "f", want: "no failed checks"},
		{name: "stale beats no failed checks", view: "1", number: 103, key: "f", setup: stale, want: prStaleWrite},
		{name: "stale beats the merge settings gate", view: "1", number: 101, key: "m", setup: stale, want: prStaleWrite},
		{name: "close a closed PR", view: "1", number: 103, key: "x", mod: func(r *refresh.Result) { r.Others[2].PR.State = "MERGED" }, want: "PR is not open"},
		{name: "stale beats a closed PR", view: "1", number: 103, key: "x", setup: stale, mod: func(r *refresh.Result) { r.Others[2].PR.State = "CLOSED" }, want: prStaleWrite},
		{name: "close with no state read", view: "1", number: 103, key: "x", mod: func(r *refresh.Result) { r.Others[2].PR.State = "" }, wantsCard: true},
	}
	for _, c := range cases {
		m := prWriteModelWith(t, c.mod)
		prGoTo(t, m, c.view, c.number)
		if c.setup != nil {
			c.setup(m)
		}
		_, cmd := m.handleKey(runeKey(c.key))
		if cmd != nil || (len(m.surfaces) == 1) != c.wantsCard || (!c.wantsCard && prStatus(m) != c.want) {
			t.Errorf("%s: cmd %t, %d surfaces, status %q, want %q", c.name, cmd != nil, len(m.surfaces), prStatus(m), c.want)
		}
	}
}

func TestOpeningTheMergeOrRerunCardReadsThePRAgain(t *testing.T) {
	for _, c := range []struct {
		key    string
		view   string
		number int
		reads  int
	}{{"m", "1", 103, 1}, {"f", "1", 101, 1}, {"a", "1", 101, 0}, {"C", "1", 101, 0}, {"R", "2", 201, 0}, {"x", "1", 103, 0}} {
		rig := newPrWriteRig(t, prNoQueue, nil)
		var clock []int
		rig.rd.onRead = func() { clock = append(clock, rig.m.workspace.pr.inflight) }
		prGoTo(t, rig.m, c.view, c.number)
		_, cmd := rig.m.handleKey(runeKey(c.key))
		if (cmd != nil) != (c.reads > 0) {
			t.Errorf("%s: cmd %t, want a read %t", c.key, cmd != nil, c.reads > 0)
		}
		rig.pump(cmd)
		if reads := rig.rd.reads(); len(reads) != c.reads || len(rig.argv()) != 0 {
			t.Errorf("%s: reads %v, calls %v, want %d reads and no write", c.key, reads, rig.argv(), c.reads)
		}
		if c.reads > 0 && (!slices.Equal(clock, []int{1}) || rig.m.workspace.pr.inflight != 0) {
			t.Errorf("%s: the refresh clock count during the read was %v and after %d, want 1 then 0", c.key, clock, rig.m.workspace.pr.inflight)
		}
	}
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.rd.read = func([]github.Ref) ([]domain.PR, []string, error) {
		p := rig.rd.prs[2]
		p.HeadOID = "2222222222222222"
		return []domain.PR{p}, nil, nil
	}
	prGoTo(t, rig.m, "1", 103)
	rig.pump(rig.press("m"))
	if len(rig.m.surfaces) != 0 || prStatus(rig.m) != prChanged {
		t.Fatalf("a head that moved under the open card: %d surfaces, status %q", len(rig.m.surfaces), prStatus(rig.m))
	}
}

func TestACardOpenReadThatFailsKeepsTheCardAndSaysSo(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	rig.rd.read = func([]github.Ref) ([]domain.PR, []string, error) { return nil, nil, errors.New("offline") }
	prGoTo(t, rig.m, "1", 103)
	rig.pump(rig.press("m"))
	prCard(t, rig.m)
	if got := prStatus(rig.m); got != "could not re-read #103: offline; showing the last refresh" || rig.m.workspace.pr.banner.Stale {
		t.Fatalf("status %q, stale %t", got, rig.m.workspace.pr.banner.Stale)
	}
}

func TestACheckingMergeLineIsReadAgainOnceAfterFiveSeconds(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, func(r *refresh.Result) { r.Others[2].PR.MergeStateStatus = "UNKNOWN" })
	prGoTo(t, rig.m, "1", 103)
	rig.pump(rig.press("m"))
	if !slices.Equal(rig.ticks, []time.Duration{5 * time.Second}) || len(rig.rd.reads()) != 2 {
		t.Fatalf("ticks %v, reads %v, want the open read and one at 5s", rig.ticks, rig.rd.reads())
	}
	rig.m.handleKey(key("esc"))
	rig.pump(rig.press("m"))
	if len(rig.ticks) != 1 {
		t.Fatalf("a second m scheduled another recheck of a line that is still checking: %v", rig.ticks)
	}
	rig2 := newPrWriteRig(t, prNoQueue, nil)
	prGoTo(t, rig2.m, "1", 103)
	rig2.pump(rig2.press("m"))
	if len(rig2.ticks) != 0 {
		t.Fatalf("a settled merge line was read again: %v", rig2.ticks)
	}
}

func TestParityStillHoldsWithWriteKeysRegistered(t *testing.T) {
	writes := []string{"a", "C", "R", "m", "f", "x"}
	for _, nc := range prHintMatrix() {
		m := prHintModel(t, nc.c)
		state := m.prRowState()
		painted := prTierPairs(m.prTiers())
		for _, key := range writes {
			spec, ok := prSpecFor(prSpecs(), key, "")
			if !ok || spec.Run == nil || !spec.Write {
				t.Fatalf("%s: %q is not a registered write key", nc.name, key)
			}
			hinted := slices.ContainsFunc(painted, func(p [2]string) bool { return p[0] == key })
			if hinted != spec.works(state) || (hinted && nc.c.readOnly) {
				t.Errorf("%s: %s hinted %t, works %t, read_only %t", nc.name, key, hinted, spec.works(state), nc.c.readOnly)
			}
			if nc.c.typing || nc.c.empty {
				continue
			}
			fresh := prHintModel(t, nc.c)
			before := prObserve(fresh)
			_, cmd := fresh.handleKey(runeKey(key))
			after := prObserve(fresh)
			if !spec.works(state) {
				want := ""
				if spec.Refuse != nil {
					want = spec.Refuse(state)
				}
				if cmd != nil || len(fresh.surfaces) != before.surfaces || (want == "" && after.status != before.status) || (want != "" && after.status != want) {
					t.Errorf("%s: unavailable %s: cmd %t, surfaces %d, status %q, want %q", nc.name, key, cmd != nil, len(fresh.surfaces), after.status, want)
				}
			}
		}
	}
}

func TestAStaleRereadAnswerOrTickIsDroppedAndNothingLeaks(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	pr := &rig.m.workspace.pr
	target := prTargetOf(rig.rd.prs[0])
	banner := pr.banner
	for _, msg := range []tea.Msg{
		prRereadMsg{gen: pr.gen - 1, err: errors.New("offline"), target: target, strict: true, clock: true},
		prRereadMsg{gen: pr.gen - 1, target: target},
		prRereadTickMsg{gen: pr.gen - 1, target: target, strict: true},
	} {
		if _, cmd, ok := rig.m.routePRMsg(msg); !ok || cmd != nil {
			t.Errorf("%T: handled %t, cmd %t", msg, ok, cmd != nil)
		}
	}
	rig.pump(nil)
	if len(rig.rd.reads()) != 0 || pr.inflight != 0 || pr.banner.Err != banner.Err || pr.banner.Stale != banner.Stale {
		t.Fatalf("a stale message acted: reads %v, inflight %d, banner %+v", rig.rd.reads(), pr.inflight, pr.banner)
	}
	rig.m.handleKey(key("esc"))
	if _, cmd, _ := rig.m.routePRMsg(prRereadTickMsg{gen: pr.gen, target: target}); cmd != nil {
		t.Error("a tick that fired after the view was left started a read")
	}
}
