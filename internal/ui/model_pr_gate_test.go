package ui

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const prWriteHead = "abcdef0123456789"

func prFailing(p *domain.PR) {
	p.Checks = []domain.Check{
		{Name: "build", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 7},
		{Name: "lint", Kind: domain.CheckRun, Conclusion: "TIMED_OUT", RunID: 8},
		{Name: "ext", Kind: domain.StatusContext, Conclusion: "ERROR"},
	}
	p.ChecksState = "FAILURE"
}

func prWritePR(n int, opts ...dt.Opt) domain.PR {
	base := func(p *domain.PR) {
		p.BaseRef, p.State, p.ChecksState, p.ReviewDecision, p.MergeStateStatus = "main", "OPEN", "SUCCESS", "APPROVED", "CLEAN"
	}
	return dt.PR("acme/web", n, append([]dt.Opt{dt.Author("someone", "User"), dt.Head(prWriteHead), base}, opts...)...)
}

var prWriteCfg = prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}

func prWriteResult() refresh.Result {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return refresh.Result{
		Login: "me-login",
		Others: []classify.Item{
			{PR: prWritePR(101, prFailing), State: classify.AwaitingHuman, NewCommits: 2},
			{PR: prWritePR(102, dt.Draft()), State: classify.NewDirect},
			{PR: prWritePR(103), State: classify.NewDirect},
		},
		Own: []classify.Item{
			{PR: prWritePR(201, dt.Author("me-login", "User"), prFailing,
				dt.ReviewBy("alice", "User", "COMMENTED", at, prWriteHead, ""),
				dt.ReviewBy("copilot", "Bot", "COMMENTED", at, prWriteHead, ""),
				dt.ReviewBy("me-login", "User", "COMMENTED", at, prWriteHead, "")), State: classify.Approved},
			{PR: prWritePR(202, dt.Author("me-login", "User"), dt.Draft()), State: classify.Quiet},
			{PR: prWritePR(203, dt.Author("me-login", "User")), State: classify.Quiet},
		},
		Repos: map[string]github.RepoInfo{"acme/web": {DefaultBranch: "main", DefaultMergeMethod: "squash", Allowed: []string{"squash"}}},
	}
}

// prWriteModelWith is the PR view with the rows of prWriteResult, which mod
// can change, read by a fetch as the view reads them.
func prWriteModelWith(t *testing.T, mod func(*refresh.Result)) *Model {
	t.Helper()
	m := prModel(t)
	m.workspace.pr.cfg = prWriteCfg
	res := prWriteResult()
	if mod != nil {
		mod(&res)
	}
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: res})
	preparedView(m)
	return m
}

func prWriteModel(t *testing.T) *Model { return prWriteModelWith(t, nil) }

// prFetchAgain answers the view with a read of res, as a refresh does.
func prFetchAgain(m *Model, res refresh.Result) {
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: res})
	preparedView(m)
}

func prGoTo(t *testing.T, m *Model, view string, number int) {
	t.Helper()
	m.handleKey(runeKey(view))
	for i := 0; i < 6 && prSelected(t, m) != number; i++ {
		m.handleKey(runeKey("j"))
	}
	if got := prSelected(t, m); got != number {
		t.Fatalf("test setup: selected #%d, want #%d", got, number)
	}
}

type prWriteRec struct{ got []prWrite }

func (r *prWriteRec) run(w prWrite) tea.Cmd {
	r.got = append(r.got, w)
	return nil
}

func prOpenWriteOn(t *testing.T, m *Model, key string, rec *prWriteRec) *prConfirmSurface {
	t.Helper()
	m.prOpenWrite(key, rec.run)
	return prCard(t, m)
}

func prCardText(t *testing.T, m *Model) string { return prCard(t, m).c.Text }

func prCardFooter(t *testing.T, m *Model) string {
	t.Helper()
	var parts []string
	for _, pair := range prCard(t, m).hints() {
		parts = append(parts, pair[0]+" "+pair[1])
	}
	return strings.Join(parts, "  ")
}

func gateState(view list.View, mod func(*prRowState)) prRowState {
	pr := prWritePR(101, prFailing)
	s := prRowState{
		View: view, Row: true, Item: classify.Item{PR: pr, NewCommits: 2}, Open: true, Rerunnable: true,
		Env: prWriteEnv{
			Login: "me-login", Cfg: prWriteCfg, Known: true,
			Info: github.RepoInfo{DefaultBranch: "main", DefaultMergeMethod: "squash", Allowed: []string{"squash"}},
		},
	}
	if mod != nil {
		mod(&s)
	}
	return s
}

func asDraft(s *prRowState) { s.Draft, s.Item.PR.IsDraft = true, true }

func withReviews(s *prRowState) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	dt.ReviewBy("alice", "User", "COMMENTED", at, prWriteHead, "")(&s.Item.PR)
}

func TestGatesFireInPrrsOrderWithPrrsTexts(t *testing.T) {
	const (
		stale = "data is stale: wait for a refresh"
		draft = "draft: not available"
	)
	cases := []struct {
		name string
		key  string
		view list.View
		mod  func(*prRowState)
		kind prWriteKind
		want string
	}{
		{"read only is silent whatever else is wrong", "a", list.Own, func(s *prRowState) { s.ReadOnly, s.Env.Stale = true, true; asDraft(s) }, "", ""},
		{"read only is silent on merge", "m", list.Others, func(s *prRowState) { s.ReadOnly = true }, "", ""},
		{"a key that is no write is silent", "v", list.Others, nil, "", ""},
		{"no row is silent", "a", list.Others, func(s *prRowState) { s.Row = false }, "", ""},

		{"approve is for others", "a", list.Own, func(s *prRowState) { s.Env.Stale = true; asDraft(s) }, "", "approve is for others' PRs"},
		{"request changes is for others", "C", list.Own, func(s *prRowState) { s.Env.Stale = true }, "", "request changes is for others' PRs"},
		{"re-request is for mine", "R", list.Others, func(s *prRowState) { s.Env.Stale = true; asDraft(s) }, "", "re-request is for my PRs"},

		{"draft beats stale for re-request", "R", list.Own, func(s *prRowState) { s.Env.Stale, s.Env.Unreadable = true, true; asDraft(s) }, "", draft},
		{"draft beats stale for merge", "m", list.Others, func(s *prRowState) { s.Env.Stale = true; asDraft(s) }, "", draft},
		{"a draft may be approved, so stale speaks", "a", list.Others, func(s *prRowState) { s.Env.Stale, s.Env.Unreadable = true, true; asDraft(s) }, "", stale},
		{"a draft may get changes requested", "C", list.Others, func(s *prRowState) { asDraft(s) }, prWriteRequestChanges, ""},
		{"a draft may be closed", "x", list.Others, func(s *prRowState) { asDraft(s) }, prWriteClose, ""},
		{"stale beats unreadable", "x", list.Others, func(s *prRowState) { s.Env.Stale, s.Env.Unreadable = true, true }, "", stale},
		{"unreadable", "x", list.Others, func(s *prRowState) {
			s.Env.Unreadable = true
			s.Item.PR.Repo = "acme/web\x1b[31m"
		}, "", "could not re-read acme/web#101: writes on it wait for a read"},
		{"stale beats the per-action refusal", "f", list.Others, func(s *prRowState) { s.Env.Stale = true; s.Item.PR.Checks = nil }, "", stale},

		{"re-request with nobody to ask", "R", list.Own, nil, "", "no reviewers to re-request"},
		{"re-request with only me and the author", "R", list.Own, func(s *prRowState) {
			at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			dt.ReviewBy("me-login", "User", "COMMENTED", at, "", "")(&s.Item.PR)
			dt.ReviewBy("someone", "User", "COMMENTED", at, "", "")(&s.Item.PR)
		}, "", "no reviewers to re-request"},
		{"re-request", "R", list.Own, withReviews, prWriteReRequest, ""},
		{"no failed checks", "f", list.Others, func(s *prRowState) { s.Item.PR.Checks = nil }, "", "no failed checks"},
		{"no re-runnable failed checks", "f", list.Others, func(s *prRowState) {
			s.Item.PR.Checks = []domain.Check{{Name: "ext", Kind: domain.StatusContext, Conclusion: "FAILURE"}}
		}, "", "no re-runnable failed checks"},
		{"re-run", "f", list.Others, nil, prWriteRerun, ""},
		{"close a merged PR", "x", list.Others, func(s *prRowState) { s.Item.PR.State = "MERGED" }, "", "PR is not open"},
		{"close a closed PR", "x", list.Own, func(s *prRowState) { s.Item.PR.State = "CLOSED" }, "", "PR is not open"},
		{"close a PR of unknown state", "x", list.Others, func(s *prRowState) { s.Item.PR.State = "" }, prWriteClose, ""},
		{"close", "x", list.Others, nil, prWriteClose, ""},
		{"approve", "a", list.Others, nil, prWriteApprove, ""},
		{"request changes", "C", list.Others, nil, prWriteRequestChanges, ""},
		{"request changes with an empty body", "C", list.Others, func(s *prRowState) {
			s.Env.Cfg.Prompts = map[string]string{"request_changes": "  "}
		}, "", "request changes: message is empty"},

		{"merge", "m", list.Others, nil, prWriteMerge, ""},
		{"merge on my PR", "m", list.Own, nil, prWriteMerge, ""},
		{"merge before the repo settings are read", "m", list.Others, func(s *prRowState) { s.Env.Known = false }, "", "repo merge settings not loaded yet, refresh first"},
		{"merge with no method", "m", list.Others, func(s *prRowState) {
			s.Env.Info = github.RepoInfo{DefaultBranch: "main", Allowed: []string{"merge", "squash"}}
		}, "", "merge: no merge method available: set merge_method in the repo config"},
		{"merge with a bad mode", "m", list.Others, func(s *prRowState) { s.Env.Cfg.MergeMode = "now" }, "", `merge: config merge_mode "now" must be auto or default`},
	}
	for _, c := range cases {
		s := gateState(c.view, c.mod)
		w, why := prGate(c.key, s)
		if w.Kind != c.kind || why != c.want {
			t.Errorf("%s: kind %q, text %q; want kind %q, text %q", c.name, w.Kind, why, c.kind, c.want)
		}
		if why != "" && w.Kind != "" {
			t.Errorf("%s: a refusal that still returned a write %+v", c.name, w)
		}
	}
}

func TestGateSnapshotsTheRowTheCardPinsTo(t *testing.T) {
	w, why := prGate("m", gateState(list.Others, nil))
	if why != "" {
		t.Fatal(why)
	}
	if w.Key != "m" || w.Kind != prWriteMerge || w.RowKey != "acme/web#101" || w.Head != prWriteHead || w.Repo != "acme/web" || w.Number != 101 || w.View != list.Others {
		t.Fatalf("snapshot %+v", w)
	}
	if want := (github.MergePlan{Method: "squash"}); w.Plan != want {
		t.Fatalf("plan %+v, want %+v", w.Plan, want)
	}
	if !reflect.DeepEqual(w.RunIDs, []int64{7, 8}) || !reflect.DeepEqual(w.Steps, []prWriteStep{prStepMerge}) {
		t.Fatalf("run ids %v, steps %v", w.RunIDs, w.Steps)
	}
}

func TestReadOnlyIsSilentAndOpensNoCard(t *testing.T) {
	m := prWriteModel(t)
	m.workspace.pr.cfg.ReadOnly = true
	rec := &prWriteRec{}
	for _, key := range []string{"a", "C", "x", "f", "m"} {
		m.prOpenWrite(key, rec.run)
	}
	prGoTo(t, m, "2", 201)
	m.prOpenWrite("R", rec.run)
	if len(m.surfaces) != 0 || len(rec.got) != 0 || m.workspace.pr.list.Transient() != "" {
		t.Fatalf("read only: %d surfaces, %d writes, status %q", len(m.surfaces), len(rec.got), m.workspace.pr.list.Transient())
	}
}

func TestARefusedKeySaysTheRefusalAndOpensNoCard(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	m.prOpenWrite("R", rec.run)
	if len(m.surfaces) != 0 || prStatus(m) != "re-request is for my PRs" {
		t.Fatalf("%d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
	prGoTo(t, m, "1", 102)
	m.prOpenWrite("m", rec.run)
	if len(m.surfaces) != 0 || prStatus(m) != "draft: not available" || len(rec.got) != 0 {
		t.Fatalf("%d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
}

func TestEnterDoesNotConfirmAWriteCard(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "a", rec)
	m.handleKey(key("enter"))
	if len(rec.got) != 0 || len(m.surfaces) != 1 {
		t.Fatalf("enter confirmed: %d writes, %d surfaces", len(rec.got), len(m.surfaces))
	}
}

func TestYConfirmsNEscCancels(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "a", rec)
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || len(m.surfaces) != 0 {
		t.Fatalf("y: %d writes, %d surfaces", len(rec.got), len(m.surfaces))
	}
	w := rec.got[0]
	if w.Kind != prWriteApprove || w.RowKey != "acme/web#101" || w.Head != prWriteHead || w.Number != 101 || w.Repo != "acme/web" {
		t.Fatalf("write %+v", w)
	}
	for _, cancel := range []tea.KeyMsg{runeKey("n"), key("esc")} {
		prOpenWriteOn(t, m, "a", rec)
		m.handleKey(cancel)
		if len(rec.got) != 1 || len(m.surfaces) != 0 || prStatus(m) != "cancelled" {
			t.Fatalf("%v: %d writes, %d surfaces, status %q", cancel, len(rec.got), len(m.surfaces), prStatus(m))
		}
	}
}

func TestEveryWriteOpensItsCardWithPrrsLineAndFooter(t *testing.T) {
	cases := []struct {
		view   string
		number int
		key    string
		line   string
		foot   string
	}{
		{"1", 101, "a", "approve acme/web#101 at abcdef0? (2 new commits since your review)", "y confirm  n/esc cancel"},
		{"1", 101, "C", "request changes on acme/web#101?", "y post  n/esc cancel"},
		{"2", 201, "R", "re-request review (humans) from: alice on acme/web#201", "y confirm  n/esc cancel  b mode"},
		{"1", 101, "f", "Re-run CI: 2 workflow runs (3 failed or cancelled checks) on acme/web#101 at abcdef0?; not re-runnable: ext", "y confirm  n/esc cancel"},
		{"1", 101, "x", `close acme/web#101 "PR 101" by someone? It can be reopened.`, "y confirm  n/esc cancel"},
	}
	for _, c := range cases {
		m := prWriteModel(t)
		prGoTo(t, m, c.view, c.number)
		prOpenWriteOn(t, m, c.key, &prWriteRec{})
		if got := prCardText(t, m); got != c.line {
			t.Errorf("%s: line %q, want %q", c.key, got, c.line)
		}
		if got := prCardFooter(t, m); got != c.foot {
			t.Errorf("%s: footer %q, want %q", c.key, got, c.foot)
		}
		if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "confirm: "+c.line[:min(len(c.line), 30)]) {
			t.Errorf("%s: the card does not paint prr's line:\n%s", c.key, frame)
		}
	}
}

func TestChangesCardPostsTheConfiguredBodyAndHasNoEditKey(t *testing.T) {
	m := prWriteModelWith(t, nil)
	m.workspace.pr.cfg.Prompts = map[string]string{"request_changes": "first {number}\n\nsecond\nthird\nfourth\nfifth"}
	rec := &prWriteRec{}
	card := prOpenWriteOn(t, m, "C", rec)
	if got, want := prCardFooter(t, m), "y post  n/esc cancel"; got != want {
		t.Fatalf("footer %q, want %q", got, want)
	}
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{"confirm: request changes on acme/web#101?", "    first 101", "    second", "    third", "    …"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the card lacks %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "fourth") || strings.Contains(frame, "e edit") {
		t.Errorf("the card shows more than prr's three lines or an edit key:\n%s", frame)
	}
	m.handleKey(runeKey("e"))
	m.handleKey(key("right"))
	if len(m.surfaces) != 1 || len(rec.got) != 0 || card.c.Text != "request changes on acme/web#101?" {
		t.Fatal("e or right did something on a card that has no editor")
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || rec.got[0].Body != "first 101\n\nsecond\nthird\nfourth\nfifth" || rec.got[0].Kind != prWriteRequestChanges {
		t.Fatalf("write %+v", rec.got)
	}
}

func TestBCyclesTheReRequestMode(t *testing.T) {
	m := prWriteModel(t)
	prGoTo(t, m, "2", 201)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "R", rec)
	want := []string{
		"re-request review (humans+bots) from: alice, copilot[bot] on acme/web#201",
		"re-request review (bots only) from: copilot[bot] on acme/web#201",
		"re-request review (humans) from: alice on acme/web#201",
	}
	for _, line := range want {
		m.handleKey(runeKey("b"))
		if got := prCardText(t, m); got != line {
			t.Fatalf("after b: %q, want %q", got, line)
		}
	}
	m.handleKey(runeKey("b"))
	m.handleKey(runeKey("b"))
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || rec.got[0].Mode != classify.ReReviewBots {
		t.Fatalf("write %+v", rec.got)
	}
	got := rec.got[0].Targets()
	if len(got) != 1 || got[0].SentLogin() != "copilot[bot]" {
		t.Fatalf("targets %+v, want the bot as it is sent", got)
	}
}

func TestAnEmptyReRequestModeSaysSoAndSendsNothing(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) {
		r.Own[0].PR.Reviews = r.Own[0].PR.Reviews[:1]
	})
	prGoTo(t, m, "2", 201)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "R", rec)
	m.handleKey(runeKey("b"))
	m.handleKey(runeKey("b"))
	if got, want := prCardText(t, m), "no bots to re-request (b changes mode)"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
	if got, want := prCardFooter(t, m), "n/esc cancel  b mode"; got != want {
		t.Fatalf("footer %q, want %q: y is not offered where it does nothing", got, want)
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 0 || len(m.surfaces) != 1 {
		t.Fatalf("y with nobody to ask: %d writes, %d surfaces", len(rec.got), len(m.surfaces))
	}
	m.handleKey(runeKey("b"))
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || rec.got[0].Mode != classify.ReReviewHumans {
		t.Fatalf("write %+v", rec.got)
	}
}

func TestTTogglesAutoForThisMerge(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	const base = "merge acme/web#101 at abcdef0 by someone into main: "
	if got := prCardText(t, m); !strings.HasPrefix(got, base+"squash, mode default? checks failure, review approved, clean, 3 checks failed or cancelled (2 re-runnable)") {
		t.Fatalf("line %q", got)
	}
	m.handleKey(runeKey("t"))
	if got := prCardText(t, m); !strings.HasPrefix(got, base+"enable auto-merge, squash, mode auto? ") {
		t.Fatalf("after t: %q", got)
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || !rec.got[0].Plan.Auto || !reflect.DeepEqual(rec.got[0].Steps, []prWriteStep{prStepMerge}) {
		t.Fatalf("write %+v", rec.got)
	}
	if m.workspace.pr.cfg.MergeMode != "" {
		t.Fatal("t changed the config")
	}
	prOpenWriteOn(t, m, "m", rec)
	if got := prCardText(t, m); !strings.Contains(got, "mode default?") {
		t.Fatalf("the toggle outlived its merge: %q", got)
	}
}

func TestAutoStartsAtTheConfiguredMode(t *testing.T) {
	m := prWriteModel(t)
	m.workspace.pr.cfg.MergeMode = "auto"
	prOpenWriteOn(t, m, "m", &prWriteRec{})
	if got := prCardText(t, m); !strings.Contains(got, "enable auto-merge, squash, mode auto?") {
		t.Fatalf("line %q", got)
	}
	m.handleKey(runeKey("t"))
	if got := prCardText(t, m); !strings.Contains(got, "squash, mode default?") {
		t.Fatalf("after t: %q", got)
	}
}

func TestMergeFRerunsThenMergesOnTheQueuePath(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) {
		r.Repos["acme/web"] = github.RepoInfo{MergeQueue: true, DefaultBranch: "main"}
	})
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	if got, want := prCardFooter(t, m), "y merge  f Re-run CI + merge  t mode  n/esc cancel"; got != want {
		t.Fatalf("footer %q, want %q", got, want)
	}
	if got := prCardText(t, m); strings.Contains(got, "merge again") || !strings.Contains(got, "add to merge queue") {
		t.Fatalf("line %q", got)
	}
	m.handleKey(runeKey("f"))
	if len(m.surfaces) != 0 || len(rec.got) != 1 {
		t.Fatalf("f: %d surfaces, %d writes", len(m.surfaces), len(rec.got))
	}
	w := rec.got[0]
	if !reflect.DeepEqual(w.Steps, []prWriteStep{prStepRerunFailed, prStepMerge}) || !reflect.DeepEqual(w.RunIDs, []int64{7, 8}) || !w.Plan.Queue || w.Head != prWriteHead {
		t.Fatalf("write %+v", w)
	}
}

func TestMergeFOffTheQueueOnlyReRunsAndSaysSo(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	if got, want := prCardFooter(t, m), "y merge  f Re-run CI  t mode  n/esc cancel"; got != want {
		t.Fatalf("footer %q, want %q", got, want)
	}
	if got := prCardText(t, m); !strings.HasSuffix(got, "; f re-runs only, then merge again when the checks pass") {
		t.Fatalf("the line does not say f only re-runs: %q", got)
	}
	m.handleKey(runeKey("t"))
	if got := prCardText(t, m); !strings.HasSuffix(got, "; f re-runs only, then merge again when the checks pass") {
		t.Fatalf("t lost the sentence: %q", got)
	}
	m.handleKey(runeKey("f"))
	if len(rec.got) != 1 {
		t.Fatalf("%d writes", len(rec.got))
	}
	if w := rec.got[0]; !reflect.DeepEqual(w.Steps, []prWriteStep{prStepRerunFailed}) || w.Plan.Queue {
		t.Fatalf("an off-queue f must never carry the merge: %+v", w)
	}
}

func TestMergeWithNothingToReRunOffersNoF(t *testing.T) {
	for name, checks := range map[string][]domain.Check{
		"no failed checks":             nil,
		"only a status context failed": {{Name: "ext", Kind: domain.StatusContext, Conclusion: "FAILURE"}},
	} {
		m := prWriteModelWith(t, func(r *refresh.Result) { r.Others[0].PR.Checks = checks })
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, "m", rec)
		if got, want := prCardFooter(t, m), "y merge  t mode  n/esc cancel"; got != want {
			t.Errorf("%s: footer %q, want %q", name, got, want)
		}
		m.handleKey(runeKey("f"))
		if len(rec.got) != 0 || len(m.surfaces) != 1 {
			t.Errorf("%s: f did something on a card that does not offer it", name)
		}
		if strings.Contains(prCardText(t, m), "re-runs only") {
			t.Errorf("%s: the line promises a re-run", name)
		}
	}
}

func TestMergeStepsRefuseARerunWithNoRunIDs(t *testing.T) {
	queue, off := github.MergePlan{Queue: true}, github.MergePlan{Method: "squash"}
	cases := []struct {
		name  string
		plan  github.MergePlan
		runs  []int64
		rerun bool
		want  []prWriteStep
		why   string
	}{
		{"plain merge", off, nil, false, []prWriteStep{prStepMerge}, ""},
		{"re-run off the queue", off, []int64{3}, true, []prWriteStep{prStepRerunFailed}, ""},
		{"re-run on the queue", queue, []int64{3}, true, []prWriteStep{prStepRerunFailed, prStepMerge}, ""},
		{"re-run with no ids off the queue", off, nil, true, nil, "merge: no re-runnable failed checks, not merged"},
		{"re-run with no ids on the queue", queue, nil, true, nil, "merge: no re-runnable failed checks, not merged"},
	}
	for _, c := range cases {
		got, why := prMergeSteps(c.plan, c.runs, c.rerun)
		if !reflect.DeepEqual(got, c.want) || why != c.why {
			t.Errorf("%s: steps %v, why %q; want %v, %q", c.name, got, why, c.want, c.why)
		}
	}
}

func TestMergeLinePrintsTheHeadAndTheCardIsPinnedToIt(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	if got := prCardText(t, m); !strings.Contains(got, " at abcdef0 ") {
		t.Fatalf("the merge line does not print the head: %q", got)
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || rec.got[0].Head != prWriteHead {
		t.Fatalf("write %+v", rec.got)
	}
}

func TestMergeBeforeTheRepoSettingsAreReadRefusesWithNoCard(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) { r.Repos = nil })
	rec := &prWriteRec{}
	m.prOpenWrite("m", rec.run)
	if len(m.surfaces) != 0 || prStatus(m) != "repo merge settings not loaded yet, refresh first" {
		t.Fatalf("%d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
}

func TestMergePlanErrorIsARefusalWithNoCard(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) {
		r.Repos["acme/web"] = github.RepoInfo{DefaultBranch: "main", Allowed: []string{"merge", "rebase"}}
	})
	m.prOpenWrite("m", (&prWriteRec{}).run)
	if len(m.surfaces) != 0 || prStatus(m) != "merge: no merge method available: set merge_method in the repo config" {
		t.Fatalf("%d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
}

func TestMergeUsesTheReposConfiguredMethod(t *testing.T) {
	m := prWriteModelWith(t, nil)
	m.workspace.pr.cfg = prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/x", MergeMethod: "rebase", MergeMode: "auto"}}}
	prOpenWriteOn(t, m, "m", &prWriteRec{})
	if got := prCardText(t, m); !strings.Contains(got, "enable auto-merge, rebase, mode auto?") {
		t.Fatalf("line %q", got)
	}
}

func TestRefreshCancelsAStaleCard(t *testing.T) {
	cases := []struct {
		name string
		do   func(m *Model)
		want string
	}{
		{"a failed read", func(m *Model) {
			m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, err: errPRTest})
		}, "confirm cancelled: data is stale"},
		{"the row can no longer be read", func(m *Model) {
			res := prWriteResult()
			res.Unreadable = map[string]bool{"acme/web#101": true}
			prFetchAgain(m, res)
		}, "confirm cancelled: data is stale"},
		{"the PR left the list", func(m *Model) {
			res := prWriteResult()
			res.Others = res.Others[1:]
			prFetchAgain(m, res)
		}, "confirm cancelled: PR changed"},
		{"the PR was closed", func(m *Model) {
			res := prWriteResult()
			res.Others[0].PR.State = "CLOSED"
			prFetchAgain(m, res)
		}, "confirm cancelled: PR changed"},
		{"the PR was hidden", func(m *Model) {
			m.workspace.pr.hidden = map[string]bool{"acme/web#101": true}
			m.prSetData()
		}, "confirm cancelled: PR changed"},
	}
	for _, c := range cases {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, "x", rec)
		c.do(m)
		if len(m.surfaces) != 0 || prStatus(m) != c.want || len(rec.got) != 0 {
			t.Errorf("%s: %d surfaces, status %q, %d writes; want status %q", c.name, len(m.surfaces), prStatus(m), len(rec.got), c.want)
		}
	}
}

var errPRTest = &testErr{"offline"}

type testErr struct{ s string }

func (e *testErr) Error() string { return e.s }

func TestRefreshRebuildsTheCardFromTheCapturedRow(t *testing.T) {
	m := prWriteModel(t)
	prGoTo(t, m, "2", 201)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "R", rec)
	m.handleKey(runeKey("b"))
	res := prWriteResult()
	res.Own[0].PR.Title = "retitled"
	res.Own[0].PR.Reviews = append(res.Own[0].PR.Reviews, domain.Review{Author: domain.Author{Login: "zed", Type: "User"}, State: "COMMENTED"})
	prFetchAgain(m, res)
	if len(m.surfaces) != 1 {
		t.Fatalf("a refresh that changed nothing important closed the card: %q", prStatus(m))
	}
	if got, want := prCardText(t, m), "re-request review (humans+bots) from: alice, copilot[bot], zed on acme/web#201"; got != want {
		t.Fatalf("rebuilt line %q, want %q (the mode survives, the reviewers are read again)", got, want)
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || len(rec.got[0].Targets()) != 3 {
		t.Fatalf("write %+v", rec.got)
	}
}

func TestRefreshKeepsTheMergeToggleAndReadsTheChecksAgain(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	m.handleKey(runeKey("t"))
	res := prWriteResult()
	res.Others[0].PR.MergeStateStatus = "BEHIND"
	prFetchAgain(m, res)
	got := prCardText(t, m)
	if !strings.Contains(got, "mode auto?") || !strings.Contains(got, "warning: behind") {
		t.Fatalf("rebuilt line %q", got)
	}
}

func TestHeadMoveCancelsMergeAndRerunCards(t *testing.T) {
	for _, key := range []string{"m", "f", "a", "C"} {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, key, rec)
		res := prWriteResult()
		res.Others[0].PR.HeadOID = "0000000ffffffff"
		prFetchAgain(m, res)
		if len(m.surfaces) != 0 || prStatus(m) != "confirm cancelled: PR changed" || len(rec.got) != 0 {
			t.Errorf("%s: %d surfaces, status %q", key, len(m.surfaces), prStatus(m))
		}
	}
	for _, c := range []struct {
		key, view string
		number    int
	}{{"x", "1", 101}, {"R", "2", 201}} {
		m := prWriteModel(t)
		prGoTo(t, m, c.view, c.number)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, c.key, rec)
		res := prWriteResult()
		res.Others[0].PR.HeadOID, res.Own[0].PR.HeadOID = "0000000ffffffff", "0000000ffffffff"
		prFetchAgain(m, res)
		if len(m.surfaces) != 1 {
			t.Errorf("%s: a head move cancelled a card that does not send the head (status %q)", c.key, prStatus(m))
			continue
		}
		m.handleKey(runeKey("y"))
		if len(rec.got) != 1 || rec.got[0].Number != c.number {
			t.Errorf("%s: after a head move y wrote %+v", c.key, rec.got)
		}
	}
}

func TestRefreshCancelsACardWhoseGateNoLongerHolds(t *testing.T) {
	cases := []struct {
		key    string
		number int
		view   string
		do     func(r *refresh.Result)
	}{
		{"m", 101, "1", func(r *refresh.Result) { r.Others[0].PR.IsDraft = true }},
		{"m", 101, "1", func(r *refresh.Result) { r.Repos = nil }},
		{"f", 101, "1", func(r *refresh.Result) { r.Others[0].PR.Checks = nil }},
		{"R", 201, "2", func(r *refresh.Result) { r.Own[0].PR.Reviews = nil }},
		{"R", 201, "2", func(r *refresh.Result) { r.Own[0].PR.IsDraft = true }},
	}
	for _, c := range cases {
		m := prWriteModel(t)
		prGoTo(t, m, c.view, c.number)
		prOpenWriteOn(t, m, c.key, &prWriteRec{})
		res := prWriteResult()
		c.do(&res)
		prFetchAgain(m, res)
		if len(m.surfaces) != 0 || prStatus(m) != "confirm cancelled: PR changed" {
			t.Errorf("%s #%d: %d surfaces, status %q", c.key, c.number, len(m.surfaces), prStatus(m))
		}
	}
}

// prReloadConfig answers the view with cfg the way its two loads do: the
// first load of a visit and r's reload.
func prReloadConfig(t *testing.T, m *Model, cfg prconfig.Config, reload bool) {
	t.Helper()
	pr := &m.workspace.pr
	if reload {
		pr.reloadSeq = pr.cfgSeq
	}
	m.handleMsg(prConfigMsg{gen: pr.gen, seq: pr.cfgSeq, cfg: cfg, reload: reload})
	if pr.cfg.ReadOnly != cfg.ReadOnly || !pr.ticking && !reload {
		t.Fatalf("test setup: the config did not apply (read only %t, ticking %t)", pr.cfg.ReadOnly, pr.ticking)
	}
}

func TestAConfigReloadToReadOnlyDropsAnOpenWriteCardSilently(t *testing.T) {
	readOnly := prWriteCfg
	readOnly.ReadOnly = true
	for _, reload := range []bool{false, true} {
		for _, c := range []struct{ key, press string }{{"x", "y"}, {"m", "y"}, {"m", "f"}} {
			m := prWriteModel(t)
			rec := &prWriteRec{}
			prOpenWriteOn(t, m, c.key, rec)
			prReloadConfig(t, m, readOnly, reload)
			if len(m.surfaces) != 0 || m.workspace.pr.list.Transient() != "" {
				t.Errorf("reload %t, %s: %d surfaces, status %q right after the reload", reload, c.key, len(m.surfaces), m.workspace.pr.list.Transient())
			}
			m.handleKey(runeKey(c.press))
			if len(rec.got) != 0 || len(m.surfaces) != 0 || m.workspace.pr.list.Transient() != "" {
				t.Errorf("reload %t, %s then %s: %d writes, %d surfaces, status %q", reload, c.key, c.press, len(rec.got), len(m.surfaces), m.workspace.pr.list.Transient())
			}
		}
	}
}

func TestAWriteCardNeverStartsUnderReadOnlyEvenIfNothingRefreshedIt(t *testing.T) {
	for _, c := range []struct{ key, press string }{{"x", "y"}, {"m", "f"}} {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, c.key, rec)
		m.workspace.pr.cfg.ReadOnly = true
		m.handleKey(runeKey(c.press))
		if len(rec.got) != 0 || len(m.surfaces) != 0 || m.workspace.pr.list.Transient() != "" {
			t.Errorf("%s then %s: %d writes, %d surfaces, status %q", c.key, c.press, len(rec.got), len(m.surfaces), m.workspace.pr.list.Transient())
		}
	}
}

func TestAConfigReloadThatChangesWhatTheCardPlannedCancelsIt(t *testing.T) {
	with := func(mod func(c *prconfig.Config)) prconfig.Config {
		c := prWriteCfg
		c.Repos = append([]prconfig.Repo(nil), c.Repos...)
		mod(&c)
		return c
	}
	cases := []struct {
		name string
		key  string
		cfg  prconfig.Config
	}{
		{"merge_method", "m", with(func(c *prconfig.Config) { c.Repos[0].MergeMethod = "rebase" })},
		{"merge_mode", "m", with(func(c *prconfig.Config) { c.MergeMode = "auto" })},
		{"repo merge_mode", "m", with(func(c *prconfig.Config) { c.Repos[0].MergeMode = "auto" })},
		{"an invalid merge_mode", "m", with(func(c *prconfig.Config) { c.MergeMode = "now" })},
		{"request_changes body", "C", with(func(c *prconfig.Config) { c.Prompts = map[string]string{"request_changes": "other words"} })},
		{"an emptied request_changes body", "C", with(func(c *prconfig.Config) { c.Prompts = map[string]string{"request_changes": " "} })},
	}
	for _, c := range cases {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, c.key, rec)
		prReloadConfig(t, m, c.cfg, true)
		if len(m.surfaces) != 0 || prStatus(m) != "confirm cancelled: data is stale" {
			t.Errorf("%s: %d surfaces, status %q", c.name, len(m.surfaces), prStatus(m))
		}
		m.handleKey(runeKey("y"))
		if len(rec.got) != 0 {
			t.Errorf("%s: a card planned under the old config wrote: %+v", c.name, rec.got)
		}
	}
}

func TestAConfigReloadThatChangesNothingTheCardUsesKeepsIt(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "m", rec)
	m.handleKey(runeKey("t"))
	line := prCardText(t, m)
	cfg := prWriteCfg
	cfg.RefreshMinutes = 9
	cfg.Teams = []string{"acme/core"}
	prReloadConfig(t, m, cfg, true)
	if len(m.surfaces) != 1 || prCardText(t, m) != line {
		t.Fatalf("%d surfaces, line %q, want %q kept with its toggle", len(m.surfaces), prCardText(t, m), line)
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || !rec.got[0].Plan.Auto {
		t.Fatalf("write %+v", rec.got)
	}
}

func TestCardTargetsTheCapturedRowNotTheCursor(t *testing.T) {
	// Each row has its own head, so a write that took the cursor's head
	// would show.
	m := prWriteModelWith(t, func(r *refresh.Result) {
		for i := range r.Others[1:] {
			r.Others[i+1].PR.HeadOID = strings.Repeat(strconv.Itoa(i+2), 16)
		}
	})
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "a", rec)
	m.handleKey(runeKey("j"))
	m.handleKey(key("down"))
	if len(m.surfaces) != 1 {
		t.Fatal("the card closed")
	}
	m.workspace.pr.list.Key("down")
	if got := prSelected(t, m); got == 101 {
		t.Fatal("test setup: the cursor did not move")
	}
	m.handleKey(runeKey("y"))
	if len(rec.got) != 1 || rec.got[0].RowKey != "acme/web#101" || rec.got[0].Number != 101 || rec.got[0].Head != prWriteHead {
		t.Fatalf("the write follows the cursor: %+v", rec.got)
	}
}

func TestACardOutlivedByItsViewWritesNothing(t *testing.T) {
	m := prWriteModel(t)
	rec := &prWriteRec{}
	prOpenWriteOn(t, m, "x", rec)
	m.workspace.pr.gen++
	m.handleKey(runeKey("y"))
	if len(rec.got) != 0 {
		t.Fatalf("a card of an earlier visit wrote: %+v", rec.got)
	}
}

func TestCardHintsAreClickable(t *testing.T) {
	t.Run("t then f on a merge card", func(t *testing.T) {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, "m", rec)
		preparedView(m)
		x, y := paintedCell(t, m, "t mode")
		m = leftClick(m, x, y)
		if got := prCardText(t, m); !strings.Contains(got, "mode auto?") {
			t.Fatalf("a click on t did not toggle: %q", got)
		}
		preparedView(m)
		x, y = paintedCell(t, m, "f Re-run CI")
		m = leftClick(m, x, y)
		if len(rec.got) != 1 || len(m.surfaces) != 0 || !rec.got[0].Plan.Auto {
			t.Fatalf("a click on f: %d writes, %d surfaces", len(rec.got), len(m.surfaces))
		}
	})
	t.Run("y confirms", func(t *testing.T) {
		m := prWriteModel(t)
		rec := &prWriteRec{}
		prOpenWriteOn(t, m, "a", rec)
		preparedView(m)
		x, y := paintedCell(t, m, "y confirm")
		m = leftClick(m, x, y)
		if len(rec.got) != 1 || len(m.surfaces) != 0 {
			t.Fatalf("a click on y: %d writes, %d surfaces", len(rec.got), len(m.surfaces))
		}
	})
	t.Run("b cycles", func(t *testing.T) {
		m := prWriteModel(t)
		prGoTo(t, m, "2", 201)
		prOpenWriteOn(t, m, "R", &prWriteRec{})
		preparedView(m)
		x, y := paintedCell(t, m, "b mode")
		m = leftClick(m, x, y)
		if got := prCardText(t, m); !strings.Contains(got, "(humans+bots)") {
			t.Fatalf("a click on b did not cycle: %q", got)
		}
	})
}

func TestEveryCardHintNamesAKeyThatWorks(t *testing.T) {
	for _, c := range []struct {
		view   string
		number int
		key    string
	}{{"1", 101, "a"}, {"1", 101, "C"}, {"2", 201, "R"}, {"1", 101, "m"}, {"1", 101, "f"}, {"1", 101, "x"}} {
		m := prWriteModel(t)
		prGoTo(t, m, c.view, c.number)
		card := prOpenWriteOn(t, m, c.key, &prWriteRec{})
		for _, pair := range card.hints() {
			name := strings.TrimPrefix(pair[0], "n/")
			works := name == "y" || name == "esc"
			for _, k := range card.c.Keys {
				works = works || k.Key == name
			}
			if !works {
				t.Errorf("%s: the footer offers %q, which no key of the card answers", c.key, pair[0])
			}
		}
		for _, k := range card.c.Keys {
			listed := false
			for _, pair := range card.hints() {
				listed = listed || pair[0] == k.Key
			}
			if !listed {
				t.Errorf("%s: key %q works but the footer does not name it", c.key, k.Key)
			}
		}
	}
}

func TestTextFromGitHubIsOneLineOnTheCardAndTheStatus(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) {
		r.Others[0].PR.Title = "evil\x1b[31m\ntitle"
		r.Others[0].PR.Author.Login = "bob\u202e"
	})
	prOpenWriteOn(t, m, "x", &prWriteRec{})
	got := prCardText(t, m)
	if strings.ContainsAny(got, "\x1b\n\u202e") || !strings.Contains(got, `"evil title" by bob?`) {
		t.Fatalf("line %q", got)
	}
}

func TestWriteGateStateComesFromTheLastRead(t *testing.T) {
	m := prWriteModelWith(t, func(r *refresh.Result) { r.Unreadable = map[string]bool{"acme/web#101": true} })
	m.prOpenWrite("a", (&prWriteRec{}).run)
	if len(m.surfaces) != 0 || prStatus(m) != "could not re-read acme/web#101: writes on it wait for a read" {
		t.Fatalf("%d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
	m.workspace.pr.banner.Stale = true
	m.prOpenWrite("a", (&prWriteRec{}).run)
	if prStatus(m) != "data is stale: wait for a refresh" {
		t.Fatalf("status %q", prStatus(m))
	}
}
