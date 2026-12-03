package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	// prRereadAfter is prr's follow-up read after a write, prRecheckAfter its
	// read of a merge line that said checking.
	prRereadAfter  = 3 * time.Second
	prRecheckAfter = 5 * time.Second
)

// prTarget is the PR a read or a write follows up: its row key, as the error
// texts name it, and the node id a targeted read asks for.
type prTarget struct {
	key string
	ref github.Ref
}

func prTargetOf(p domain.PR) prTarget {
	return prTarget{key: list.RowKey(p), ref: github.Ref{Repo: p.Repo, ID: p.ID}}
}

// prRereadMsg answers a targeted read. strict is the read that confirms a
// write: its failure leaves the data stale, which blocks writes until a read
// lands. clock is the read an open card asked for.
type prRereadMsg struct {
	gen    uint64
	poller *refresh.Poller
	res    refresh.Result
	err    error
	target prTarget
	strict bool
	clock  bool
}

// prRereadTickMsg is a read that waits on a timer.
type prRereadTickMsg struct {
	gen    uint64
	target prTarget
	strict bool
}

// prIsOpen counts a PR whose state was not read as open, as prr does.
func prIsOpen(state string) bool { return state == "" || state == "OPEN" }

func prRerunnable(p domain.PR) bool {
	plan := domain.PlanRerunFailed(p.Checks)
	return plan.Failed > 0 && len(plan.Runs) > 0
}

// prRunWriteKey is a write key: the gates and the card, and for a card with a
// failed-checks list, the read that tells whether it is still true.
func prRunWriteKey(key string) func(*Model, prRowState) (tea.Cmd, bool) {
	return func(m *Model, _ prRowState) (tea.Cmd, bool) { return m.prWriteKey(key), true }
}

// prWriteRefuse is what the key says where its hint is hidden: the gate's
// text, so prr's order and words hold.
func prWriteRefuse(key string) func(prRowState) string {
	return func(s prRowState) string {
		_, why := prGate(key, s)
		return why
	}
}

func (m *Model) prWriteKey(key string) tea.Cmd {
	pr := &m.workspace.pr
	before := len(m.surfaces)
	cmd := m.prOpenWrite(key, m.prRunWrite)
	item, _, ok := pr.list.Selected()
	if len(m.surfaces) == before || (key != "m" && key != "f") || !ok {
		return cmd
	}
	target := prTargetOf(item.PR)
	cmds := []tea.Cmd{cmd, m.prRereadCmd(target, false, true)}
	if key == "m" && (item.PR.MergeStateStatus == "" || item.PR.MergeStateStatus == "UNKNOWN") && !pr.rechecked[target.key] {
		if pr.rechecked == nil {
			pr.rechecked = map[string]bool{}
		}
		pr.rechecked[target.key] = true
		cmds = append(cmds, m.prRereadTickCmd(target, false, prRecheckAfter))
	}
	return tea.Batch(cmds...)
}

// prRunWrite is the executor of the six writes: it acts only on the write
// its card captured. A row with a write in flight is refused, and so is any
// write under read_only, whatever opened its card.
func (m *Model) prRunWrite(w prWrite) tea.Cmd {
	pr := &m.workspace.pr
	if m.prReadOnly() || pr.busy[w.RowKey] != "" {
		return nil
	}
	busy, done := prWriteTexts(w)
	wr := github.NewWriter(prNewRunner())
	if pr.busy == nil {
		pr.busy = map[string]string{}
	}
	pr.busy[w.RowKey] = strings.Fields(busy)[0]
	m.prSetData()
	target := prTargetOf(w.Item.PR)
	return m.prTrackWrite(busy, done, &target, func(ctx context.Context) error { return prExecWrite(ctx, wr, w) })
}

// prWriteTexts are prr's busy and done lines for the write.
func prWriteTexts(w prWrite) (busy, done string) {
	ref := w.Ref
	switch w.Kind {
	case prWriteApprove:
		return "approving " + ref + "...", "approved " + ref
	case prWriteRequestChanges:
		return "requesting changes on " + ref + "...", "changes requested on " + ref
	case prWriteReRequest:
		return "requesting review on " + ref + "...", "review requested on " + ref
	case prWriteRerun:
		return "re-running failed checks on " + ref + "...", "re-run requested on " + ref
	case prWriteClose:
		return "closing " + ref + "...", "closed " + ref
	}
	runs := strconv.Itoa(len(w.RunIDs)) + " runs on " + ref
	switch {
	case slices.Equal(w.Steps, []prWriteStep{prStepRerunFailed}):
		return "re-running " + runs + "...", "re-running " + runs + "; merge again when they pass"
	case slices.Contains(w.Steps, prStepRerunFailed):
		return "re-running checks, then merging " + ref + "...", "merge requested for " + ref
	}
	return "merging " + ref + "...", "merge requested for " + ref
}

// prExecWrite sends the write's calls in order and stops at the first error.
// The head it pins is the one the card captured, never the row's now. A write
// is never sent again: nothing here retries.
func prExecWrite(ctx context.Context, wr github.Writer, w prWrite) error {
	switch w.Kind {
	case prWriteApprove:
		return prWriteFailed("approve", wr.Approve(ctx, w.Repo, w.Number, w.Head))
	case prWriteRequestChanges:
		return prWriteFailed("request changes", wr.RequestChanges(ctx, w.Repo, w.Number, w.Head, w.Body))
	case prWriteReRequest:
		var logins []string
		for _, r := range w.Targets() {
			logins = append(logins, r.SentLogin())
		}
		if len(logins) == 0 {
			return errors.New(action.NoReviewers)
		}
		return prWriteFailed("re-request review", wr.ReRequest(ctx, w.Repo, w.Number, logins))
	case prWriteClose:
		return prWriteFailed("close", wr.Close(ctx, w.Repo, w.Number))
	case prWriteRerun, prWriteMerge:
		return prExecSteps(ctx, wr, w)
	}
	return fmt.Errorf("%s: nothing to do", w.Kind)
}

func prExecSteps(ctx context.Context, wr github.Writer, w prWrite) error {
	if len(w.Steps) == 0 {
		return fmt.Errorf("%s: nothing to do", w.Kind)
	}
	merging := slices.Contains(w.Steps, prStepMerge)
	for _, step := range w.Steps {
		switch step {
		case prStepRerunFailed:
			err := wr.RerunFailed(ctx, w.Repo, w.RunIDs)
			if err != nil && merging {
				return errors.New("merge: re-run failed, not merged: " + prWriteErrText("re-run", err))
			}
			if err != nil {
				return prWriteFailed("re-run", err)
			}
		case prStepMerge:
			if err := wr.Merge(ctx, w.Repo, w.Number, w.Head, w.Plan); err != nil {
				return prWriteFailed("merge", err)
			}
		}
	}
	return nil
}

// prWriteFailed says an error by its stderr or its sentinel under the
// operation's name, never by the command line.
func prWriteFailed(op string, err error) error {
	if err == nil {
		return nil
	}
	return errors.New(prWriteErrText(op, err))
}

func prWriteErrText(op string, err error) string {
	if text := prErrText(err); text != prFirstLine(err.Error()) {
		return op + ": " + text
	}
	return prFirstLine(err.Error())
}

// prWriteSettled frees the row when its write answered and starts the reads
// that confirm it: now, and once more 3 s later after a success. Neither shows
// the clock, and a quitting or left view starts none.
func (m *Model) prWriteSettled(msg prTrackedMsg) tea.Cmd {
	pr := &m.workspace.pr
	delete(pr.busy, msg.write.key)
	if !pr.on {
		return nil
	}
	m.prSetData()
	if m.effects.Quitting {
		return nil
	}
	read := m.prRereadCmd(*msg.write, true, false)
	if msg.err != nil {
		return read
	}
	return tea.Batch(read, m.prRereadTickCmd(*msg.write, true, prRereadAfter))
}

func (m *Model) prRereadTickCmd(t prTarget, strict bool, after time.Duration) tea.Cmd {
	gen := m.workspace.pr.gen
	return prTick(after, func(time.Time) tea.Msg { return prRereadTickMsg{gen: gen, target: t, strict: strict} })
}

func (m *Model) prRereadTicked(msg prRereadTickMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on || m.effects.Quitting {
		return nil
	}
	return m.prRereadCmd(msg.target, msg.strict, false)
}

// prRereadCmd reads one PR again by node id, bounded, off the update path.
func (m *Model) prRereadCmd(t prTarget, strict, clock bool) tea.Cmd {
	pr := &m.workspace.pr
	p, gen, now := pr.poller, pr.gen, prNow()
	if p == nil || t.ref.ID == "" {
		return nil
	}
	var start tea.Cmd
	if clock {
		start = m.prClockStart()
	}
	return tea.Batch(start, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prFetchTimeout)
		defer cancel()
		res, err := p.Reread(ctx, now, []github.Ref{t.ref})
		return prRereadMsg{gen: gen, poller: p, res: res, err: err, target: t, strict: strict, clock: clock}
	})
}

// prRereadAnswered takes a targeted read. A strict one that failed leaves the
// data stale until a read lands; one that did not is a warning, and under the
// clock a status line, with the last refresh kept.
func (m *Model) prRereadAnswered(msg prRereadMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		return nil
	}
	if msg.clock {
		m.prClockStop()
	}
	if msg.poller != pr.poller {
		return nil
	}
	if msg.err != nil {
		why := prRereadWhy(msg.err)
		text := "refresh of " + msg.target.key + ": " + why
		if msg.strict {
			pr.banner, pr.targetErr = list.Banner{Err: text, Stale: len(pr.others)+len(pr.own) > 0}, text
		} else {
			pr.banner.Warnings = append(slices.Clone(pr.banner.Warnings), text)
		}
		if msg.clock {
			m.prSay("could not re-read #" + msg.target.key[strings.LastIndex(msg.target.key, "#")+1:] + ": " + why + "; showing the last refresh")
		}
		m.prSetData()
		return nil
	}
	pr.takeRead(msg.res)
	if pr.targetErr != "" && pr.banner.Err == pr.targetErr {
		pr.banner, pr.targetErr = list.Banner{}, ""
	}
	pr.banner.Warnings = msg.res.Warnings
	if !prStillChecking(pr, msg.target.key) {
		delete(pr.rechecked, msg.target.key)
	}
	m.prSetData()
	return nil
}

func prRereadWhy(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timed out after " + prFetchTimeout.String()
	}
	return prErrText(err)
}

// prStillChecking is whether the PR is listed with a merge line that is still
// unknown.
func prStillChecking(pr *prState, key string) bool {
	for _, items := range [][]classify.Item{pr.others, pr.own} {
		for _, it := range items {
			if list.RowKey(it.PR) == key {
				return it.PR.MergeStateStatus == "" || it.PR.MergeStateStatus == "UNKNOWN"
			}
		}
	}
	return false
}
