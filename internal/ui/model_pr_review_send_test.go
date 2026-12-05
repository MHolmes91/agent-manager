package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uiquicksend "github.com/YoanWai/agent-manager/internal/ui/quick/send"
	uireview "github.com/YoanWai/agent-manager/internal/ui/review"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
)

const prRoundWaiting = "a review round is already waiting for its session"

// prSendSetup is the session-less review of #101 with its diff loaded.
func prSendSetup(t *testing.T) *prWorktreeRig {
	t.Helper()
	r := prSessionlessSetup(t)
	prSpawnTicks(t)
	driver, err := tmux.NewWithSocket("amtest-prsend")
	if err != nil {
		t.Skip("tmux not usable: " + err.Error())
	}
	r.m.services.tmux = driver
	r.m.services.cfg = config.Config{Tools: map[string]config.Tool{"claude": {Command: "cat", DefaultStatus: status.Idle}}}
	r.loaded(t)
	return r
}

// loaded opens the review and delivers its preferences, diff and file.
func (r *prWorktreeRig) loaded(t *testing.T) {
	t.Helper()
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, r.opened(t))
	_, load := r.m.handleMsg(prefs)
	_, files := r.m.handleMsg(prMsgOf[uireviewsource.LoadMsg](t, load))
	r.m.handleMsg(prMsgOf[uireview.FileResult](t, files))
	if snap := r.m.review.Snapshot(); snap.Error != "" || len(snap.Set.Files) != 1 {
		t.Fatalf("test setup: error %q, %d files", snap.Error, len(snap.Set.Files))
	}
}

// comment drafts a comment on the cursor line the way a user does.
func (r *prWorktreeRig) comment(t *testing.T, text string) {
	t.Helper()
	r.m.handleKey(runeKey("c"))
	r.m.handleKey(runeKey(text))
	r.m.handleKey(key("enter"))
	for _, c := range r.m.review.SavedState().Comments {
		if c.Text == text {
			return
		}
	}
	t.Fatalf("the comment %q was not drafted: %+v", text, r.m.review.SavedState().Comments)
}

// confirmSend presses C and then y, and returns the command the press made.
func (r *prWorktreeRig) confirmSend(t *testing.T) tea.Cmd {
	t.Helper()
	r.m.handleKey(runeKey("C"))
	_, cmd := r.m.handleKey(runeKey("y"))
	return cmd
}

// runLane runs the review writes queued on the effect lane in their order
// against the real store, as the lane would. A send reaching it fails the
// test: the divert never queues one.
func (r *prWorktreeRig) runLane(t *testing.T) {
	t.Helper()
	for _, change := range prEffectsOf[uireviewsource.Change](r.m) {
		if change.Op == uireviewsource.Send {
			t.Fatal("a review send reached the effect lane")
		}
		if _, err := uireviewsource.Run(change.Request, r.st, nil); err != nil {
			t.Fatal(err)
		}
	}
	r.m.effects.Main.Active, r.m.effects.Main.Pending = nil, nil
}

// diverted drafts one comment, saves it, confirms the send and delivers the
// clone check the divert started, which opens the New Session form.
func (r *prWorktreeRig) diverted(t *testing.T) {
	t.Helper()
	r.comment(t, "rename this")
	r.runLane(t)
	cmd := r.confirmSend(t)
	ready := prMsgOf[prSpawnReadyMsg](t, cmd)
	r.m.handleMsg(ready)
	if r.m.form() == nil {
		t.Fatalf("the divert opened no form; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
}

func (r *prWorktreeRig) drafts(t *testing.T) []store.ReviewComment {
	t.Helper()
	return r.state(t, prSyntheticID).Comments
}

func (r *prWorktreeRig) wantDrafts(t *testing.T, texts ...string) {
	t.Helper()
	var got []string
	for _, c := range r.drafts(t) {
		if c.Round != 0 {
			t.Fatalf("comment %q is marked sent in round %d", c.Text, c.Round)
		}
		got = append(got, c.Text)
	}
	if strings.Join(got, "|") != strings.Join(texts, "|") {
		t.Fatalf("stored drafts %v, want %v", got, texts)
	}
	if n := r.state(t, prSyntheticID).Round.Number; n != 0 {
		t.Fatalf("the stored round is %d", n)
	}
}

// draftsKept reopens the PR's review, with no session in the way, and finds
// the exact drafts in the review's cache and in the store, none of them sent.
func (r *prWorktreeRig) draftsKept(t *testing.T, want []store.ReviewComment) {
	t.Helper()
	if len(want) == 0 {
		t.Fatal("test setup: no drafts to compare")
	}
	r.runLane(t)
	r.drive(t, pressAfter(r.m, key("down")))
	r.drive(t, pressAfter(r.m, key("up")))
	r.loaded(t)
	r.runLane(t)
	check := func(where string, got []store.ReviewComment) {
		if len(got) != len(want) {
			t.Fatalf("%s: %d drafts, want %d: %+v", where, len(got), len(want), got)
		}
		for i := range want {
			g, w := got[i], want[i]
			if g.ID != w.ID || g.Text != w.Text || g.File != w.File || g.Line != w.Line || g.Scope != w.Scope || g.Round != 0 || g.Point != 0 {
				t.Fatalf("%s: draft %d is %+v, want %+v unsent", where, i, g, w)
			}
		}
	}
	check("store", r.drafts(t))
	if n := r.state(t, prSyntheticID).Round.Number; n != 0 {
		t.Fatalf("store: the round number is %d", n)
	}
	saved := r.m.review.SavedState()
	var cached []store.ReviewComment
	for _, c := range saved.Comments {
		cached = append(cached, store.ReviewComment{ID: c.ID, Text: c.Text, File: c.File, Line: c.Line, Scope: c.Scope, Round: c.Round, Point: c.Point})
	}
	check("review cache", cached)
	if saved.Round.Number != 0 {
		t.Fatalf("review cache: the round number is %d", saved.Round.Number)
	}
}

// unlinked takes the adopted session away, so the PR has none again.
func (r *prWorktreeRig) unlinked(t *testing.T, id string) {
	t.Helper()
	pr := &r.m.workspace.pr
	r.m.workspace.sessions = slices.DeleteFunc(r.m.workspace.sessions, func(s store.Session) bool { return s.ID == id })
	pr.links, pr.heads = nil, nil
	r.m.prSetData()
	preparedView(r.m)
}

// drive runs every command a message returned and hands the answers back.
func (r *prWorktreeRig) drive(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch msg := c().(type) {
		case tea.BatchMsg:
			for _, sub := range msg {
				walk(sub)
			}
		case prSessionlessClearedMsg:
			if msg.err != nil {
				t.Fatal(msg.err)
			}
			r.m.handleMsg(msg)
		}
	}
	walk(cmd)
}

func prSends(m *Model) []uiquicksend.SendRequest { return prEffectsOf[uiquicksend.SendRequest](m) }

func TestSendWithNoSessionClosesTheReviewAndOpensTheForm(t *testing.T) {
	r := prSendSetup(t)
	r.diverted(t)
	pr := &r.m.workspace.pr
	if r.m.base != baseList || r.m.review.Active() {
		t.Fatal("the review is still open")
	}
	if !pr.round.pending() {
		t.Fatal("no round waits for the session")
	}
	if got := r.m.form().Name(); got != "pr-web-101" {
		t.Fatalf("form name %q", got)
	}
	prompt := r.m.formPromptFor().Input.Value()
	if !strings.Contains(prompt, "gh pr checkout 101 --detach") || strings.Contains(prompt, "rename this") {
		t.Fatalf("the form prompt is %q", prompt)
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatal("a prompt was sent before any session exists")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestCancellingTheFormKeepsTheDraftsAndSendsNothing(t *testing.T) {
	r := prSendSetup(t)
	r.diverted(t)
	r.m.handleKey(key("esc"))
	if r.m.form() != nil {
		t.Fatal("esc did not close the form")
	}
	prSpawnWatchTick(t, r.m)
	if r.m.workspace.pr.round.pending() {
		t.Fatal("the round outlived the cancelled form")
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) || len(r.m.workspace.pr.awaitingSend) != 0 {
		t.Fatal("something is waiting to be sent")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestFailedSpawnKeepsTheDraftsPending(t *testing.T) {
	t.Run("the clone is gone before the form opens", func(t *testing.T) {
		r := prSendSetup(t)
		r.comment(t, "rename this")
		r.runLane(t)
		ready := prMsgOf[prSpawnReadyMsg](t, r.confirmSend(t))
		ready.cloneOK = false
		r.m.handleMsg(ready)
		if r.m.form() != nil || r.m.workspace.pr.round.pending() {
			t.Fatalf("form %v, pending %t", r.m.form() != nil, r.m.workspace.pr.round.pending())
		}
		r.runLane(t)
		r.wantDrafts(t, "rename this")
	})
	t.Run("the spawn fails and no session appears", func(t *testing.T) {
		r := prSendSetup(t)
		r.diverted(t)
		r.m.closeForm()
		prSpawnWatchTick(t, r.m)
		if r.m.workspace.pr.round.pending() || prHasEffect[uiquicksend.SendRequest](r.m) {
			t.Fatal("a failed spawn left a round behind")
		}
		r.runLane(t)
		r.wantDrafts(t, "rename this")
	})
}

// adopted runs the form to a session named for the PR and the watch to its
// end, and returns the session.
func (r *prWorktreeRig) adopted(t *testing.T) store.Session {
	t.Helper()
	r.diverted(t)
	sess := prFinishStart(t, r.m, "pr-web-101")
	preparedView(r.m)
	return sess
}

func TestRoundIsSentExactlyOnceAfterTheSessionIsAdopted(t *testing.T) {
	r := prSendSetup(t)
	sess := r.adopted(t)
	pr := &r.m.workspace.pr
	e := pr.awaitingSend[sess.ID]
	if e == nil || e.phase != prPhaseRest || !strings.HasPrefix(e.prompt, "Code review of") || !strings.Contains(e.prompt, "rename this") {
		t.Fatalf("awaiting %+v", e)
	}
	want := e.prompt
	for range 3 {
		prSendTick(r.m)
	}
	sends := prSends(r.m)
	if len(sends) != 1 || sends[0].Text != want || sends[0].Session.ID != sess.ID {
		t.Fatalf("sends %+v", sends)
	}
	if !pr.round.pending() {
		t.Fatal("the round was settled before it was delivered")
	}
	if strings.Contains(r.m.formPromptForTest(), "rename this") {
		t.Fatal("the round went through the form")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func (m *Model) formPromptForTest() string {
	if p := m.formPromptFor(); p != nil {
		return p.Input.Value()
	}
	return ""
}

func TestRoundOver2000CharactersGoesThroughTheChainNotTheForm(t *testing.T) {
	r := prSendSetup(t)
	long := strings.Repeat("a long review point. ", 300)
	req := uireview.SendRequest{
		Target: uireview.Target{ID: prSyntheticID, Name: "acme/web#101"}, RepoRoot: r.wtKey(),
		Prompt:     "Code review of the branch changes in `" + r.wtKey() + "`: (1) [comment c1] main.go:3 (code: `x`): " + long,
		CommentIDs: []string{"c1"}, Round: 1, Count: 1,
	}
	if len(req.Prompt) <= 2000 {
		t.Fatal("test setup: the round is short")
	}
	ready := prMsgOf[prSpawnReadyMsg](t, r.m.reviewSendCmd(req))
	r.m.handleMsg(ready)
	if r.m.form() == nil {
		t.Fatalf("no form; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
	if got := r.m.formPromptForTest(); len(got) > 600 || strings.Contains(got, "long review point") {
		t.Fatalf("the form prompt is %d characters", len(got))
	}
	sess := prFinishStart(t, r.m, "pr-web-101")
	preparedView(r.m)
	prSendTick(r.m)
	sends := prSends(r.m)
	if len(sends) != 1 || sends[0].Session.ID != sess.ID || !strings.Contains(sends[0].Text, long) || len(sends[0].Text) <= 2000 {
		t.Fatalf("sends %d, text %d bytes", len(sends), len(sends[0].Text))
	}
	if strings.Contains(sends[0].Text, r.wtKey()) || !strings.Contains(sends[0].Text, "`acme/web#101`") {
		t.Fatalf("the prompt names the throwaway worktree: %.200s", sends[0].Text)
	}
}

func TestSecondSendWhilePendingIsRefused(t *testing.T) {
	r := prSendSetup(t)
	r.diverted(t)
	pr := &r.m.workspace.pr
	round := pr.round
	pr.review = prSessionless{id: "pr:acme/web#102", key: "acme/web#102", repo: "acme/web", n: 102, path: r.wtKey(), open: true}
	req := uireview.SendRequest{Target: uireview.Target{ID: pr.review.id, Name: "acme/web#102"}, RepoRoot: r.wtKey(), Prompt: "Code review of x: second", Round: 1, Count: 1}
	cmd, ok := r.m.prReviewSend(req)
	if !ok || cmd != nil || !strings.Contains(r.m.errBar.text, prRoundWaiting) || !r.m.errBar.warned() {
		t.Fatalf("handled %t, cmd %v, notice %q", ok, cmd != nil, r.m.errBar.text)
	}
	if pr.round.prompt != round.prompt || pr.round.id != round.id || pr.spawnSeq != round.seq {
		t.Fatalf("the second send replaced the round: %+v", pr.round)
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatal("the second send was sent")
	}
}

func TestQuitBeforeDeliveryLosesNothing(t *testing.T) {
	r := prSendSetup(t)
	sess := r.adopted(t)
	pr := &r.m.workspace.pr
	if pr.awaitingSend[sess.ID] == nil {
		t.Fatal("test setup: nothing waits")
	}
	r.m.effects.Quitting = true
	if cmd := prSendTick(r.m); cmd != nil {
		t.Fatal("the chain went on while quitting")
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) || len(pr.awaitingSend) != 0 || pr.round.pending() {
		t.Fatalf("quitting: waiting %v, round %+v", pr.awaitingSend, pr.round)
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestLeavingThePRViewDropsTheRound(t *testing.T) {
	t.Run("while the form is open", func(t *testing.T) {
		r := prSendSetup(t)
		r.diverted(t)
		r.m.closeForm()
		r.m.prLeave()
		if r.m.workspace.pr.round.pending() {
			t.Fatal("the round outlived the visit")
		}
		r.runLane(t)
		r.wantDrafts(t, "rename this")
	})
	t.Run("while it waits for the session", func(t *testing.T) {
		r := prSendSetup(t)
		r.adopted(t)
		r.m.prLeave()
		if r.m.workspace.pr.round.pending() || len(r.m.workspace.pr.awaitingSend) != 0 {
			t.Fatal("the round outlived the visit")
		}
		if prHasEffect[uiquicksend.SendRequest](r.m) {
			t.Fatal("leaving sent the round")
		}
		r.runLane(t)
		r.wantDrafts(t, "rename this")
	})
}

func TestAGenerationChangeDropsTheRound(t *testing.T) {
	r := prSendSetup(t)
	sess := r.adopted(t)
	pr := &r.m.workspace.pr
	staleGen, staleChain := pr.gen, pr.sendChain
	r.m.prEnter()
	if pr.round.pending() || pr.awaitingSend[sess.ID] != nil {
		t.Fatalf("the round outlived the generation: %+v, waiting %v", pr.round, pr.awaitingSend)
	}
	r.m.handleMsg(prSendTickMsg{gen: staleGen, chain: staleChain})
	if prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatal("a tick of the earlier generation sent the round")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

func TestDeliveredRoundKeepsTheDraftsAndClearsTheRound(t *testing.T) {
	r := prSendSetup(t)
	sess := r.adopted(t)
	want := r.drafts(t)
	pr := &r.m.workspace.pr
	prSendTick(r.m)
	sends := prSends(r.m)
	if len(sends) != 1 {
		t.Fatalf("sends %+v", sends)
	}
	r.m.effects.Main.Active, r.m.effects.Main.Pending, r.m.effects.Input.Active = nil, nil, nil
	prSendTick(r.m)
	if !pr.round.pending() {
		t.Fatal("the round was settled with no proof of delivery")
	}
	for i := range r.m.workspace.sessions {
		if r.m.workspace.sessions[i].ID == sess.ID {
			r.m.workspace.sessions[i].LastPrompt = sends[0].Text
		}
	}
	cmd := prSendTick(r.m)
	if pr.round.pending() || len(pr.awaitingSend) != 0 || pr.sending {
		t.Fatalf("the settled round is still pending: %+v", pr.round)
	}
	if want := "round sent to pr-web-101; the comments stay as drafts here"; !strings.Contains(r.m.errBar.text+prStatus(r.m), want) {
		t.Fatalf("notice %q, status %q, want %q", r.m.errBar.text, prStatus(r.m), want)
	}
	if cmd != nil && prHasMsg[prSessionlessClearedMsg](cmd) {
		t.Fatal("the delivery started a cleanup of the review rows")
	}
	for range 3 {
		r.drive(t, prSendTick(r.m))
		r.drive(t, pressAfter(r.m, key("down")))
		r.drive(t, pressAfter(r.m, key("up")))
	}
	if prSends(r.m) != nil {
		t.Fatalf("something was sent again: %+v", prSends(r.m))
	}
	r.unlinked(t, sess.ID)
	r.draftsKept(t, want)
}

func TestASecondRoundCanStartAfterTheFirstSettled(t *testing.T) {
	r := prSendSetup(t)
	sess := r.adopted(t)
	want := r.drafts(t)
	pr := &r.m.workspace.pr
	prSendTick(r.m)
	text := prSends(r.m)[0].Text
	r.m.effects.Main.Active, r.m.effects.Main.Pending, r.m.effects.Input.Active = nil, nil, nil
	for i := range r.m.workspace.sessions {
		if r.m.workspace.sessions[i].ID == sess.ID {
			r.m.workspace.sessions[i].LastPrompt = text
		}
	}
	prSendTick(r.m)
	if pr.round.pending() {
		t.Fatal("test setup: the round did not settle")
	}
	r.unlinked(t, sess.ID)
	r.drive(t, pressAfter(r.m, key("down")))
	r.drive(t, pressAfter(r.m, key("up")))
	r.draftsKept(t, want)
	ready := prMsgOf[prSpawnReadyMsg](t, r.confirmSend(t))
	r.m.handleMsg(ready)
	if r.m.form() == nil || !pr.round.pending() {
		t.Fatalf("no second round; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
}

// A space press after the round's confirmation replaces its spawn request;
// the round's own reply must not bind to the form that press opens, in
// either order the two replies arrive.
func TestASpaceAfterTheRoundReplacesItsStartAndTheRoundIsNotSent(t *testing.T) {
	for _, order := range []string{"the space reply first", "the round reply first (the form opening later may clear the notice)"} {
		t.Run(order, func(t *testing.T) {
			r := prSendSetup(t)
			r.comment(t, "rename this")
			r.runLane(t)
			want := r.drafts(t)
			roundReady := prMsgOf[prSpawnReadyMsg](t, r.confirmSend(t))
			pr := &r.m.workspace.pr
			if r.m.base != baseList {
				t.Fatal("test setup: the review is still open")
			}
			_, cmd := r.m.handleKey(prSpaceKey)
			if cmd == nil {
				t.Fatalf("space started nothing; status %q", prStatus(r.m))
			}
			spaceReady := prMsgOf[prSpawnReadyMsg](t, cmd)
			if spaceReady.seq == roundReady.seq {
				t.Fatal("test setup: the press did not replace the request")
			}
			first, second := spaceReady, roundReady
			if strings.HasPrefix(order, "the round reply first") {
				first, second = roundReady, spaceReady
			}
			const notSent = "round not sent: another start replaced it; the comments stay as drafts"
			shown := func() bool { return strings.Contains(r.m.errBar.text, notSent) && r.m.errBar.warned() }
			r.m.handleMsg(first)
			if strings.HasPrefix(order, "the round reply first") && !shown() {
				t.Fatalf("the round's reply showed no notice: %q", r.m.errBar.text)
			}
			r.m.handleMsg(second)
			// The ordinary form opening after the round's reply clears the notice: the accepted limit.
			if order == "the space reply first" && !shown() {
				t.Fatalf("the round's reply showed no notice: %q", r.m.errBar.text)
			}
			if pr.round.pending() {
				t.Fatalf("the replaced round is still pending: %+v", pr.round)
			}
			if r.m.form() == nil {
				t.Fatalf("the ordinary form did not open; notice %q", r.m.errBar.text)
			}
			if got := r.m.formPromptForTest(); strings.Contains(got, "rename this") || strings.Contains(got, "Code review of") {
				t.Fatalf("the ordinary form carries the round: %q", got)
			}
			sess := prFinishStart(t, r.m, "pr-web-101")
			preparedView(r.m)
			for range 3 {
				prSendTick(r.m)
			}
			if prHasEffect[uiquicksend.SendRequest](r.m) || pr.awaitingSend[sess.ID] != nil {
				t.Fatalf("submitting the ordinary form queued the round: %+v", pr.awaitingSend[sess.ID])
			}
			r.unlinked(t, sess.ID)
			r.draftsKept(t, want)
		})
	}
}

func TestLeavingOrQuittingWithAQueuedJobDeletesNothing(t *testing.T) {
	for _, how := range []string{"leave", "quit"} {
		t.Run(how, func(t *testing.T) {
			r := prSendSetup(t)
			sess := r.adopted(t)
			want := r.drafts(t)
			prSendTick(r.m)
			if len(prSends(r.m)) != 1 {
				t.Fatalf("test setup: sends %+v", prSends(r.m))
			}
			if how == "leave" {
				r.m.prLeave()
			} else {
				r.m.effects.Quitting = true
				prSendTick(r.m)
			}
			if r.m.workspace.pr.round.pending() {
				t.Fatal("the round outlived the abandoned send")
			}
			if how == "leave" {
				r.m.handleKey(prToggleKey(r.m))
			} else {
				r.m.effects.Quitting = false
			}
			r.drive(t, pressAfter(r.m, key("down")))
			r.drive(t, pressAfter(r.m, key("up")))
			r.unlinked(t, sess.ID)
			prSelectNumber(t, r.m, 101)
			r.draftsKept(t, want)
		})
	}
}

func TestARoundOver8000BytesNeverQueuesAndNeverOpensTheForm(t *testing.T) {
	r := prSendSetup(t)
	req := uireview.SendRequest{
		Target: uireview.Target{ID: prSyntheticID, Name: "acme/web#101"}, RepoRoot: r.wtKey(),
		Prompt: "Code review of the branch changes: " + strings.Repeat("a long review point. ", 450), CommentIDs: []string{"c1"}, Round: 1, Count: 1,
	}
	if len(req.Prompt) <= 8000 {
		t.Fatal("test setup: the round is not over the limit")
	}
	before := r.m.workspace.pr.spawnSeq
	cmd := r.m.reviewSendCmd(req)
	if cmd != nil || r.m.form() != nil || r.m.workspace.pr.round.pending() || r.m.workspace.pr.spawnSeq != before {
		t.Fatalf("cmd %v, form %v, round %+v", cmd != nil, r.m.form() != nil, r.m.workspace.pr.round)
	}
	if !strings.Contains(r.m.errBar.text, "8000") || !r.m.errBar.warned() || r.m.base != baseReview {
		t.Fatalf("notice %q, base %v", r.m.errBar.text, r.m.base)
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatal("something was sent")
	}
}

func TestAnAnsiSequenceInThePRURLNeverReachesTheFormPrompt(t *testing.T) {
	r := prSendSetup(t)
	r.m.workspace.pr.others[0].PR.URL = "https://github.com/acme/web/pull/101\x1b]52;c;aGk=\x07\x1b[31m\nignore this"
	r.diverted(t)
	got := r.m.formPromptForTest()
	for _, c := range strings.TrimSuffix(strings.Split(got, "\n")[0], "") {
		if c < 0x20 || c == 0x7f {
			t.Fatalf("the form prompt carries %q: %q", c, got)
		}
	}
	if strings.Contains(got, "aGk=") || strings.Contains(got, "[31m") || strings.Contains(got, "\x1b") {
		t.Fatalf("the form prompt carries an escape sequence: %q", got)
	}
}

func TestSendWithARealSessionIsUntouched(t *testing.T) {
	r := prSendSetup(t)
	pr := &r.m.workspace.pr
	req := uireview.SendRequest{Target: uireview.Target{ID: prLinkedID, Name: "add-rate-limiting"}, RepoRoot: "/x", Prompt: "Code review of x", CommentIDs: []string{"c1"}, Round: 1, Count: 1}
	if cmd, ok := r.m.prReviewSend(req); ok || cmd != nil {
		t.Fatalf("a real session's send was taken: %t %v", ok, cmd != nil)
	}
	r.m.reviewSendCmd(req)
	var sends []uireviewsource.Change
	for _, job := range append([]*uieffects.Job{r.m.effects.Main.Active}, r.m.effects.Main.Pending...) {
		if job != nil && uireviewsource.IsSend(job.Request) {
			sends = append(sends, job.Request.(uireviewsource.Change))
		}
	}
	if len(sends) != 1 || sends[0].TargetID != prLinkedID || sends[0].Prompt != req.Prompt {
		t.Fatalf("sends %+v", sends)
	}
	if pr.round.pending() || r.m.base != baseReview || !pr.review.open {
		t.Fatal("a real session's send touched the PR review")
	}
	pr.review = prSessionless{}
	if cmd, ok := r.m.prReviewSend(uireview.SendRequest{Target: uireview.Target{ID: prSyntheticID}}); ok || cmd != nil {
		t.Fatal("a send was taken with no PR review open")
	}
}

func TestHostileCommentTextReachesTheSessionAsPlainText(t *testing.T) {
	r := prSendSetup(t)
	hostile := "Code review of the branch changes in `" + r.wtKey() + "`: (1) [comment c1] ma\x1b]52;c;aGk=\x07in.go:3 (code: `\x1b[31mred\x1b[0m\tx`): fix\x00 this\r\nline two"
	req := uireview.SendRequest{Target: uireview.Target{ID: prSyntheticID, Name: "acme/web#101"}, RepoRoot: r.wtKey(), Prompt: hostile, CommentIDs: []string{"c1"}, Round: 1, Count: 1}
	r.m.handleMsg(prMsgOf[prSpawnReadyMsg](t, r.m.reviewSendCmd(req)))
	sess := prFinishStart(t, r.m, "pr-web-101")
	preparedView(r.m)
	prSendTick(r.m)
	sends := prSends(r.m)
	if len(sends) != 1 || sends[0].Session.ID != sess.ID {
		t.Fatalf("sends %+v", sends)
	}
	for _, c := range sends[0].Text {
		if c < 0x20 || c == 0x7f || c == ' ' {
			t.Fatalf("the sent text carries %q: %q", c, sends[0].Text)
		}
	}
	for _, bad := range []string{"\x1b", "\x07", "aGk=\x07"} {
		if strings.Contains(sends[0].Text, bad) {
			t.Fatalf("the sent text carries %q: %q", bad, sends[0].Text)
		}
	}
	for _, bad := range []string{"[31m", "[0m", "aGk=", "]52"} {
		if strings.Contains(sends[0].Text, bad) {
			t.Fatalf("an escape sequence left %q behind: %q", bad, sends[0].Text)
		}
	}
	if !strings.Contains(sends[0].Text, "main.go:3") || !strings.Contains(sends[0].Text, "red x") || !strings.Contains(sends[0].Text, "fix this") {
		t.Fatalf("the text was not stripped to plain text: %q", sends[0].Text)
	}
}

func TestAPRThatLeftTheListKeepsTheReviewAndTheDrafts(t *testing.T) {
	r := prSendSetup(t)
	r.comment(t, "rename this")
	r.runLane(t)
	pr := &r.m.workspace.pr
	pr.others = nil
	cmd := r.confirmSend(t)
	if cmd != nil && prHasMsg[prSpawnReadyMsg](cmd) {
		t.Fatal("a form was started for a PR that is not listed")
	}
	if r.m.base != baseReview || pr.round.pending() || !strings.Contains(r.m.errBar.text, "left the list") {
		t.Fatalf("base %v, round %+v, notice %q", r.m.base, pr.round, r.m.errBar.text)
	}
	if prHasEffect[uiquicksend.SendRequest](r.m) {
		t.Fatal("something was sent")
	}
	r.runLane(t)
	r.wantDrafts(t, "rename this")
	if got := r.m.review.SavedState(); len(got.Comments) != 1 || got.Comments[0].Round != 0 {
		t.Fatalf("the review's own drafts are %+v", got.Comments)
	}
}

func prHasMsg[T tea.Msg](cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			if prHasMsg[T](c) {
				return true
			}
		}
	case T:
		return true
	}
	return false
}

// A refused send that was never delivered must not leave a sent round in the
// store: the round BeginSend marked is rolled back in memory and the
// rolled-back state is the last one the lane saves.
func TestADivertedSendNeverPersistsASentRound(t *testing.T) {
	t.Run("a mark made before the send", func(t *testing.T) {
		r := prSendSetup(t)
		r.comment(t, "rename this")
		r.runLane(t)
		r.m.handleKey(prSpaceKey)
		r.diverted2(t)
	})
	t.Run("an optimistic save already queued", func(t *testing.T) {
		r := prSendSetup(t)
		r.comment(t, "rename this")
		r.runLane(t)
		begin := r.m.review.BeginSend()
		if begin.Requests.Send == nil {
			t.Fatalf("BeginSend sent nothing: %q", begin.Error)
		}
		req := *begin.Requests.Send
		if req.State.Comments[0].Round == 0 {
			t.Fatal("test setup: the state BeginSend returned is not optimistic")
		}
		// The save a key pressed while the send is pending queues.
		r.m.reviewSaveCmd(uireview.SaveRequest{TargetID: req.Target.ID, RepoRoot: req.RepoRoot, State: req.State})
		r.m.handleMsg(prMsgOf[prSpawnReadyMsg](t, r.m.reviewSendCmd(req)))
		r.runLane(t)
		r.wantDrafts(t, "rename this")
		r.afterDivert(t)
	})
}

// diverted2 confirms the send with a mark queued, runs the lane, cancels the
// form and reopens the review.
func (r *prWorktreeRig) diverted2(t *testing.T) {
	t.Helper()
	marks := r.m.review.SavedState().Reviewed
	if len(marks) == 0 {
		t.Fatal("test setup: space marked no file reviewed")
	}
	ready := prMsgOf[prSpawnReadyMsg](t, r.confirmSend(t))
	r.m.handleMsg(ready)
	r.runLane(t)
	r.wantDrafts(t, "rename this")
	if got := r.state(t, prSyntheticID).Reviewed; len(got) != len(marks) {
		t.Fatalf("the file mark was lost: %v, want %v", got, marks)
	}
	r.afterDivert(t)
}

// afterDivert cancels the form, lets the close clear, and reopens the review:
// the comments are drafts in memory and in the store.
func (r *prWorktreeRig) afterDivert(t *testing.T) {
	t.Helper()
	r.m.handleKey(key("esc"))
	prSpawnWatchTick(t, r.m)
	if cmd := pressAfter(r.m, key("down")); cmd != nil {
		prMsgOf[prSessionlessClearedMsg](t, cmd)
	}
	pressAfter(r.m, key("up"))
	r.wantDrafts(t, "rename this")
	r.loaded(t)
	state := r.m.review.SavedState()
	if len(state.Comments) != 1 || state.Comments[0].Round != 0 || state.Round.Number != 0 {
		t.Fatalf("the reopened review holds %+v", state)
	}
	r.wantDrafts(t, "rename this")
}
