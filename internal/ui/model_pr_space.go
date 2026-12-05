package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uiquicksend "github.com/YoanWai/agent-manager/internal/ui/quick/send"
	uilifecycle "github.com/YoanWai/agent-manager/internal/ui/session/lifecycle"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	prNoSession      = "no session: space starts one"
	prDeadFocus      = "dead: space revives and sends"
	prWaitingRefused = "waiting for input: answer it first"
	prSendEvery      = time.Second
	prSendTicks      = 90
)

// prPhase is what a prompt waits for before it moves on.
type prPhase int

const (
	prPhaseRestore prPhase = iota
	prPhaseRevive
	prPhaseRest
	prPhaseSent
)

// prAwait is a prompt for a session that is not ready for it yet. steps are
// the plan's steps after the one in flight; left counts the ticks it may
// still wait.
type prAwait struct {
	name, prompt string
	phase        prPhase
	steps        []action.Step
	left         int
	// key is the row the prompt is for. jobID is the lane job that carries
	// the send; priorSame is whether the session already showed this very
	// prompt when it was queued, which then proves nothing about the send.
	key       string
	jobID     uint64
	priorSame bool
	// done, when set, is told how the prompt ended, once: true when the
	// session showed it, false when it was given up or abandoned.
	done func(sent bool)
}

// prSendTickMsg carries the visit and the chain it belongs to, so a tick of
// an abandoned chain never runs beside the one that replaced it.
type prSendTickMsg struct{ gen, chain uint64 }

// prSpacePlan is the prompt for the row and the plan that delivers it to the
// session res names. The prompt is checked in its final form, as the plan
// delivers it.
func (m *Model) prSpacePlan(item classify.Item, mine bool, res link.Resolution) (action.Plan, string, error) {
	pr := &m.workspace.pr
	prompt, err := action.Prompt(pr.cfg, item.PR, item, mine)
	if err != nil {
		return action.Plan{}, "", err
	}
	plan := action.PlanFor(res, link.Tag(item.PR), pr.cfg.RepoGroup(item.PR.Repo), prompt)
	forSend := !slices.ContainsFunc(plan.Steps, func(s action.Step) bool { return s.Kind == action.Spawn })
	if err := action.ValidatePrompt(prompt, forSend); err != nil {
		return action.Plan{}, "", fmt.Errorf("prompt for %s: %w", item.PR.Repo, err)
	}
	return plan, prompt, nil
}

func prSessionName(s store.Session) string {
	if s.Name != "" {
		return list.OneLine(s.Name)
	}
	return list.OneLine(s.ID)
}

func prAtRest(s store.Session) bool { return s.Status == status.Idle || s.Status == status.Finished }

// prRunSpace is space. On a row with no session it starts one through the
// New Session form; on a row that has one it asks, and enter delivers the
// prompt, bringing the session back first when it needs it.
func prRunSpace(m *Model, s prRowState) (tea.Cmd, bool) {
	pr := &m.workspace.pr
	res := pr.resolved[list.RowKey(s.Item.PR)]
	if res.SessionID == "" {
		return m.prStartSession(s), true
	}
	sess, ok := m.sessionByID(res.SessionID)
	if !ok {
		m.prSay(prNoSession)
		return nil, true
	}
	plan, prompt, err := m.prSpacePlan(s.Item, s.View == list.Own, res)
	if err != nil {
		m.prSay(prSpaceError(err))
		return nil, true
	}
	if len(plan.Steps) == 1 && sess.Status == status.Waiting {
		m.prSay(prWaitingRefused)
		return nil, true
	}
	gen := pr.gen
	return m.prOpenConfirm(prConfirm{
		Kind: ConfirmEnter, Text: plan.Confirm, Preview: strings.Split(prompt, "\n"),
		Run: func() tea.Cmd { return m.prRunPlan(gen, list.RowKey(s.Item.PR), plan, prompt) },
	}), true
}

func prSpaceError(err error) string {
	if err == action.ErrNothingToSend {
		return err.Error()
	}
	return prFirstLine(err.Error())
}

// prRunPlan runs the plan's first step now and leaves the rest to the tick
// chain, which moves on as each step finishes and sends once, at rest.
func (m *Model) prRunPlan(gen uint64, key string, plan action.Plan, prompt string) tea.Cmd {
	pr := &m.workspace.pr
	if gen != pr.gen || !pr.on || len(plan.Steps) == 0 {
		m.reportWarn("the PR view changed: nothing was sent")
		return nil
	}
	first := plan.Steps[0]
	sess, ok := m.sessionByID(first.SessionID)
	if !ok {
		m.prSay(prNoSession)
		return nil
	}
	name := prSessionName(sess)
	if _, waiting := pr.awaitingSend[sess.ID]; waiting {
		m.prSay("already sending to " + name)
		return nil
	}
	e := &prAwait{name: name, prompt: prompt, steps: plan.Steps[1:], left: prSendTicks, key: key}
	switch first.Kind {
	case action.Send:
		if sess.Status == status.Waiting {
			m.prSay(prWaitingRefused)
			return nil
		}
		return m.prDeliver(sess, e)
	case action.Revive:
		e.phase = prPhaseRevive
		m.prSay("reviving " + name + "...")
		cmd := m.queueLifecycle(uilifecycle.Target{Action: uilifecycle.Revive, Sessions: []store.Session{sess}}, true, "")
		return tea.Batch(cmd, m.nextEffectCmd(), m.prAwaitSend(sess.ID, e))
	case action.Restore:
		e.phase = prPhaseRestore
		m.prSay("restoring " + name + "...")
		cmd := m.queueLifecycle(uilifecycle.Target{Action: uilifecycle.Restore, Sessions: []store.Session{sess}}, false, "")
		return tea.Batch(cmd, m.nextEffectCmd(), m.prAwaitSend(sess.ID, e))
	}
	return nil
}

// prDeliver queues the one send of the prompt for a session that can take it
// now.
func (m *Model) prDeliver(sess store.Session, e *prAwait) tea.Cmd {
	return tea.Batch(m.prQueueSend(sess, e), m.prAwaitSend(sess.ID, e))
}

// prQueueSend hands the prompt to the lane. The entry stays until the row
// shows the prompt, which is when it is said to be sent.
func (m *Model) prQueueSend(sess store.Session, e *prAwait) tea.Cmd {
	// The row as it is now, not as the caller saw it: a revive changes the
	// launch the send is checked against.
	if cur, ok := m.sessionByID(sess.ID); ok {
		sess = cur
	}
	e.phase, e.priorSame = prPhaseSent, sess.LastPrompt == e.prompt
	m.enqueueEffect(uiquicksend.SendRequest{Session: sess, Text: e.prompt}, 0, false)
	e.jobID = m.prSendJob(sess.ID, e.prompt)
	m.prSendSay("sending to "+e.name+"...", false)
	return m.nextEffectCmd()
}

// prSendJob is the lane job that carries the send just queued, 0 when the
// queue refused it.
func (m *Model) prSendJob(id, prompt string) uint64 {
	var found uint64
	for _, lane := range m.effects.Lanes() {
		for _, job := range append([]*uieffects.Job{lane.Active}, lane.Pending...) {
			if job == nil {
				continue
			}
			if req, ok := job.Request.(uiquicksend.SendRequest); ok && req.Session.ID == id && req.Text == prompt {
				found = max(found, job.ID)
			}
		}
	}
	return found
}

func (m *Model) prOnLane(jobID uint64) bool {
	for _, lane := range m.effects.Lanes() {
		if lane.Active != nil && lane.Active.ID == jobID {
			return true
		}
		for _, job := range lane.Pending {
			if job.ID == jobID {
				return true
			}
		}
	}
	return false
}

// prAwaitSend records the entry and starts the chain when none is running.
func (m *Model) prAwaitSend(id string, e *prAwait) tea.Cmd {
	pr := &m.workspace.pr
	if pr.awaitingSend == nil {
		pr.awaitingSend = map[string]*prAwait{}
	}
	pr.awaitingSend[id] = e
	if pr.sending {
		return nil
	}
	pr.sending = true
	pr.sendChain++
	return m.prSendTickCmd()
}

func (m *Model) prSendTickCmd() tea.Cmd {
	gen, chain := m.workspace.pr.gen, m.workspace.pr.sendChain
	return prTick(prSendEvery, func(time.Time) tea.Msg { return prSendTickMsg{gen: gen, chain: chain} })
}

// prSendSay shows a step of a send on the list while it is showing, and on
// the status bar when a session covers it or the text is a warning.
func (m *Model) prSendSay(text string, warn bool) {
	switch {
	case warn:
		m.reportWarn(list.OneLine(text))
	case m.prActive():
		m.prSay(text)
	default:
		m.reportDone(list.OneLine(text))
	}
}

func (m *Model) prSendTicked(msg prSendTickMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || msg.chain != pr.sendChain || !pr.on || !pr.sending {
		return nil
	}
	if m.effects.Quitting {
		m.prAbandonSends("quitting")
		return nil
	}
	ids := make([]string, 0, len(pr.awaitingSend))
	for id := range pr.awaitingSend {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var cmds []tea.Cmd
	for _, id := range ids {
		cmds = append(cmds, m.prAdvanceSend(id, pr.awaitingSend[id]))
	}
	if len(pr.awaitingSend) == 0 {
		pr.sending = false
		return tea.Batch(cmds...)
	}
	return tea.Batch(append(cmds, m.prSendTickCmd())...)
}

// prAdvanceSend moves one prompt on when what it waits for has happened,
// and gives it up when the session is gone or the time is spent.
func (m *Model) prAdvanceSend(id string, e *prAwait) tea.Cmd {
	pr := &m.workspace.pr
	sess, ok := m.sessionByID(id)
	if !ok {
		m.prSendFail(id, e, "not sent to "+e.name+": the session is gone")
		return nil
	}
	if e.left--; e.left < 0 {
		if e.phase == prPhaseSent {
			m.prSendFail(id, e, "could not confirm that "+e.name+" got the prompt")
		} else {
			m.prSendFail(id, e, "gave up waiting for "+e.name+": the prompt was not sent")
		}
		return nil
	}
	if e.phase != prPhaseSent {
		if why := m.prLinkLost(e, id); why != "" {
			m.prSendFail(id, e, "not sent to "+e.name+": "+why)
			return nil
		}
	}
	pending := m.ledger.lifecycle.Pending[id] != ""
	switch e.phase {
	case prPhaseSent:
		switch {
		case e.jobID == 0:
			m.prSendFail(id, e, "not sent to "+e.name)
		case m.prOnLane(e.jobID):
		case e.priorSame:
			m.prSendFail(id, e, "could not confirm that "+e.name+" got the prompt")
		case sess.LastPrompt == e.prompt:
			delete(pr.awaitingSend, id)
			if e.done != nil {
				e.done(true)
			} else {
				m.prSendSay("sent to "+e.name, false)
			}
		}
	case prPhaseRestore:
		if pending || sess.Archived {
			return nil
		}
		return m.prNextStep(sess, e)
	case prPhaseRevive:
		if pending || sess.Status == status.Dead {
			return nil
		}
		return m.prNextStep(sess, e)
	case prPhaseRest:
		if !pending && prAtRest(sess) {
			return m.prQueueSend(sess, e)
		}
	}
	return nil
}

// prSendFail gives a prompt up and says why. A review round that was given
// up says its comments are still drafts.
func (m *Model) prSendFail(id string, e *prAwait, text string) {
	delete(m.workspace.pr.awaitingSend, id)
	if e.done != nil {
		text += "; the review comments stay as drafts"
		e.done(false)
	}
	m.prSendSay(text, true)
}

// prLinkLost says why a prompt no longer belongs to the session it waits
// for: the PR left the list, or its link now names another session or none.
func (m *Model) prLinkLost(e *prAwait, id string) string {
	pr := &m.workspace.pr
	if !slices.ContainsFunc(m.prAllPRs(), func(p domain.PR) bool { return list.RowKey(p) == e.key }) {
		return "the PR left the list"
	}
	if pr.resolved[e.key].SessionID != id {
		return "the link changed"
	}
	return ""
}

// prNextStep starts the plan's next step for a session whose last one has
// finished. A revive is skipped when the restore already brought the agent
// back.
func (m *Model) prNextStep(sess store.Session, e *prAwait) tea.Cmd {
	if len(e.steps) > 0 && e.steps[0].Kind == action.Revive {
		e.steps = e.steps[1:]
		if sess.Status == status.Dead {
			e.phase = prPhaseRevive
			m.prSendSay("reviving "+e.name+"...", false)
			cmd := m.queueLifecycle(uilifecycle.Target{Action: uilifecycle.Revive, Sessions: []store.Session{sess}}, true, "")
			return tea.Batch(cmd, m.nextEffectCmd())
		}
	}
	e.phase = prPhaseRest
	if prAtRest(sess) {
		return m.prQueueSend(sess, e)
	}
	return nil
}

// prAbandonSends drops every prompt still waiting and says so, so leaving
// the view or quitting never sends one later. A prompt already handed to the
// lane is past recall and is not mentioned.
func (m *Model) prAbandonSends(reason string) {
	pr := &m.workspace.pr
	ids := make([]string, 0, len(pr.awaitingSend))
	for id := range pr.awaitingSend {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	waiting := pr.awaitingSend
	pr.awaitingSend, pr.sending = nil, false
	pr.sendChain++
	for _, id := range ids {
		e := waiting[id]
		if e.phase != prPhaseSent {
			text := "not sent to " + e.name + ": " + reason
			if e.done != nil {
				text += "; the review comments stay as drafts"
			}
			m.reportWarn(list.OneLine(text))
		}
		if e.done != nil {
			e.done(false)
		}
	}
}
