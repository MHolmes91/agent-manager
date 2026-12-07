package ui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/store"
	uireview "github.com/YoanWai/agent-manager/internal/ui/review"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const (
	prRoundNone = iota
	prRoundForm
	prRoundSending

	prRoundBusy     = "a review round is already waiting for its session"
	prRoundReplaced = "round not sent: another start replaced it; the comments stay as drafts"
	// The branch picker can move a PR review onto a sibling or the clone's
	// own checkout, whose annotations the PR's session must not receive.
	prRoundHasSession = "PR %d has a session: the comments stay as drafts; after esc, u unlinks it and ctrl+r reopens them (this changes the link)"
	prRoundElsewhere  = "this review is on another checkout: press esc, then ctrl+r to reopen the PR's own worktree, then send"
)

// prRound is the review round sent from a PR diff with no session, from the
// divert until it is delivered or dropped. The comments themselves stay
// drafts under the PR's own id throughout, and nothing here ever deletes
// them: the send chain's confirmation is not a receipt. stage is the form while the New Session form and its watch run, and
// sending once the new session is adopted and the send chain holds the
// prompt. seq numbers the spawn request that opens the form, and chain the
// watch that follows it.
type prRound struct {
	stage      int
	id, key    string
	prompt     string
	seq, chain uint64
}

func (r prRound) pending() bool { return r.stage != prRoundNone }

// prReviewSend takes a send from the PR's own review, which has no session
// to type into: the round waits for one the New Session form starts. A send
// from any other review is left to the review's own worker. The root is
// compared as text with the canonical one the open command stored: this runs
// on the update path, where no filesystem call belongs.
func (m *Model) prReviewSend(req uireview.SendRequest) (tea.Cmd, bool) {
	pr := &m.workspace.pr
	if !pr.review.open || req.Target.ID != pr.review.id {
		return nil, false
	}
	m.prRoundRollBack(req)
	if filepath.Clean(req.RepoRoot) != filepath.Clean(pr.review.path) {
		m.reportWarn(list.OneLine(prRoundElsewhere))
		return nil, true
	}
	cmd, why := m.prRoundBegin(req)
	if why != "" {
		m.reportWarn(list.OneLine(why))
		return nil, true
	}
	return cmd, true
}

// prRoundRollBack takes back the round BeginSend marked, which nothing has
// delivered: the comments are drafts again in memory, and the state saved
// last on the lane is the one from before the round. A save of the marked
// state queued earlier, by a key pressed while the send was pending, runs
// first and is overwritten.
func (m *Model) prRoundRollBack(req uireview.SendRequest) {
	m.review.ApplySend(uireview.SendResult{
		TargetID: req.Target.ID, RepoRoot: req.RepoRoot, CommentIDs: req.CommentIDs, PreviousRound: req.PreviousRound,
		Round: req.Round, Count: req.Count, TargetName: req.Target.Name, Outcome: uireview.SendRefused,
	})
	m.enqueueEffect(uireviewsource.Change{Request: uireviewsource.Request{
		Op: uireviewsource.Save, TargetID: req.Target.ID, RepoRoot: req.RepoRoot, State: req.PreviousState,
	}}, 0, false)
}

// prRoundBegin stores the round, closes the review and starts the session's
// form; or says why not, leaving the review open.
func (m *Model) prRoundBegin(req uireview.SendRequest) (tea.Cmd, string) {
	pr := &m.workspace.pr
	m.prRoundFollow()
	t := pr.review
	switch {
	case pr.round.pending():
		return nil, prRoundBusy
	case m.effects.Quitting || !pr.on:
		return nil, "the PR view is closed: nothing was sent, the comments stay as drafts"
	}
	item, ok := m.prItem(t.key)
	if !ok {
		return nil, fmt.Sprintf("PR %d left the list: nothing was sent, the comments stay as drafts", t.n)
	}
	if pr.resolved[t.key].SessionID != "" {
		return nil, fmt.Sprintf(prRoundHasSession, t.n)
	}
	prompt := prRoundPrompt(req, t)
	if err := action.ValidatePrompt(prompt, true); err != nil {
		return nil, "review round: " + err.Error() + ": nothing was sent, the comments stay as drafts; remove some comments and send again"
	}
	p := item.PR
	p.URL = list.OneLine(p.URL)
	plan := action.PlanFor(link.Resolution{}, link.Tag(p), pr.cfg.RepoGroup(p.Repo), action.StartPrompt(p))
	spawn, why := m.prSpawnStart(p, plan)
	if why != "" {
		return nil, why + ": nothing was sent, the comments stay as drafts"
	}
	pr.round = prRound{stage: prRoundForm, id: t.id, key: t.key, prompt: prompt, seq: pr.spawnSeq}
	return tea.Batch(m.closeDiff(), spawn), ""
}

func (m *Model) prItem(key string) (classify.Item, bool) {
	pr := &m.workspace.pr
	for _, items := range [][]classify.Item{pr.own, pr.others} {
		for _, it := range items {
			if list.RowKey(it.PR) == key {
				return it, true
			}
		}
	}
	return classify.Item{}, false
}

// prRoundPrompt is the round as the session gets it: the throwaway worktree
// it names is gone by then, so the PR stands in for it, and it is plain text
// on one line, as the prompts of the PR view are.
func prRoundPrompt(req uireview.SendRequest, t prSessionless) string {
	ref := list.OneLine(t.repo) + "#" + strconv.Itoa(t.n)
	text := strings.ReplaceAll(req.Prompt, "`"+req.RepoRoot+"`", "`"+ref+"`")
	return action.Clean(strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(ansi.Strip(text)))
}

// prRoundOpened binds the round to the form its own clone check opened. The
// watch chain only grows when a form opens, so an unchanged chain means this
// reply opened none, and a newer spawn request means a later start has
// replaced the round's: either way the round is dropped, never attached to
// another form's watch.
func (m *Model) prRoundOpened(msg prSpawnReadyMsg, chainBefore uint64) {
	pr := &m.workspace.pr
	r := &pr.round
	if r.stage != prRoundForm || msg.seq != r.seq {
		return
	}
	w := pr.spawnWatch
	switch {
	case pr.spawnSeq != r.seq:
		m.prRoundDrop(false)
		m.prSendSay(prRoundReplaced, true)
	case w.active && w.key == r.key && w.chain != chainBefore:
		r.chain = w.chain
	default:
		m.prRoundDrop(false)
	}
}

// prRoundFollow drops a round whose form watch ended without a session: the
// form was cancelled, the spawn failed, or the app is quitting.
func (m *Model) prRoundFollow() {
	pr := &m.workspace.pr
	r := &pr.round
	if r.stage != prRoundForm || r.chain == 0 {
		return
	}
	if w := pr.spawnWatch; pr.on && w.active && w.chain == r.chain {
		return
	}
	m.prRoundDrop(!m.effects.Quitting && pr.on)
}

// prRoundDrop forgets the round, which nothing delivered: its comments are
// drafts in the store still.
func (m *Model) prRoundDrop(say bool) {
	pr := &m.workspace.pr
	if !pr.round.pending() {
		return
	}
	pr.round = prRound{}
	for id, e := range pr.awaitingSend {
		if e.done != nil {
			delete(pr.awaitingSend, id)
		}
	}
	if pr.sending && len(pr.awaitingSend) == 0 {
		pr.sending = false
		pr.sendChain++
	}
	if say {
		m.prSendSay("no session was started: the review comments stay as drafts", false)
	}
}

// prRoundAdopt queues the round on the send chain for the session the form
// made, which sends it once the session is ready and says when it did.
func (m *Model) prRoundAdopt(sess store.Session) tea.Cmd {
	pr := &m.workspace.pr
	r := &pr.round
	if w := pr.spawnWatch; r.stage != prRoundForm || r.chain != w.chain || w.key != r.key {
		return nil
	}
	name := prSessionName(sess)
	if _, waiting := pr.awaitingSend[sess.ID]; waiting {
		m.prRoundDrop(false)
		m.prSendSay("round not sent: "+name+" already has a message waiting; the comments stay as drafts", true)
		return nil
	}
	r.stage = prRoundSending
	m.prSendSay("sending the review round to "+name+" when it is ready...", false)
	return m.prAwaitSend(sess.ID, &prAwait{name: name, prompt: r.prompt, phase: prPhaseRest, left: prSendTicks, key: r.key, done: func(sent bool) { m.prRoundDone(sent, name) }})
}

// prRoundDone ends the round. The comments are never deleted, whatever the
// outcome: LastPrompt does not prove the agent took the prompt, so they stay
// as drafts in the store and in the review, and the user removes them.
func (m *Model) prRoundDone(sent bool, name string) {
	m.workspace.pr.round = prRound{}
	if sent {
		m.prSendSay("round sent to "+name+"; the comments stay as drafts here", false)
	}
}
