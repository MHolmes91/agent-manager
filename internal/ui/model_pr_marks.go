package ui

import (
	"context"
	"errors"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	prHandledText   = "handled: behind h until something new happens"
	prUnhandledText = "handled mark cleared"
	prUnlinkedText  = "unlinked"
	prNoLinkText    = "no session linked"
)

var errPRNoState = errors.New("the PR state is not open")

// prMarkMsg answers a write to the state store with its snapshots after it
// and, for a handled mark, the last read classified again with the mark.
type prMarkMsg struct {
	prTrackedMsg
	store      prLinkStore
	poller     *refresh.Poller
	links      map[string]string
	hidden     map[string]bool
	res        refresh.Result
	reclassify bool
}

// prMarkCmd says busy now and runs write on the store in a cmd. A write
// with no done text says nothing when it succeeds, so it claims no track
// id and leaves an earlier action's done text alone.
func (m *Model) prMarkCmd(busy, done string, reclassify bool, write func(prLinkStore) error) tea.Cmd {
	pr := &m.workspace.pr
	m.prSay(busy)
	var id uint64
	if done != "" {
		pr.trackSeq++
		id = pr.trackSeq
	}
	st, p, now := pr.store, pr.poller, prNow()
	msg := prMarkMsg{prTrackedMsg: prTrackedMsg{gen: pr.gen, id: id, done: done}, store: st, poller: p}
	return func() tea.Msg {
		if st == nil {
			msg.err = errPRNoState
			return msg
		}
		msg.err = write(st)
		msg.links, msg.hidden = st.Links(), st.Hidden()
		if reclassify && p != nil {
			msg.res, msg.reclassify = p.Reclassify(now)
		}
		return msg
	}
}

// prMarked says the result, then takes the snapshots only for the visit
// and the store that asked.
func (m *Model) prMarked(msg prMarkMsg) {
	m.prTracked(msg.prTrackedMsg)
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on || msg.store == nil || msg.store != pr.store {
		return
	}
	pr.links, pr.hidden = msg.links, msg.hidden
	if msg.reclassify && msg.poller == pr.poller {
		pr.others, pr.own = msg.res.Others, msg.res.Own
	}
	m.prSetData()
}

func prRunBrowser(m *Model, s prRowState) (tea.Cmd, bool) {
	rd, repo, n, gen := github.NewReader(prNewRunner()), s.Item.PR.Repo, s.Item.PR.Number, m.workspace.pr.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prTrackTimeout)
		defer cancel()
		return prTrackedMsg{gen: gen, prefix: "open: ", err: rd.OpenInBrowser(ctx, repo, n)}
	}, true
}

// prRunHandled marks the PR at its latest activity and head, as prr does,
// so activity the last read has not seen yet still counts as new.
func prRunHandled(m *Model, s prRowState) (tea.Cmd, bool) {
	key := list.RowKey(s.Item.PR)
	if s.Handled {
		return m.prMarkCmd(prUnhandledText, prUnhandledText, true, func(st prLinkStore) error {
			return st.SetHandled(key, classify.Mark{}, false)
		}), true
	}
	mark := classify.Mark{At: classify.LatestActivity(s.Item.PR), Head: s.Item.PR.HeadOID}
	if mark.At.IsZero() {
		// GitHub times are whole seconds, so activity later in this second
		// still counts as new.
		mark.At = prNow().Truncate(time.Second)
	}
	return m.prMarkCmd(prHandledText, prHandledText, true, func(st prLinkStore) error {
		return st.SetHandled(key, mark, true)
	}), true
}

func prRunHide(m *Model, s prRowState) (tea.Cmd, bool) {
	key, on := list.RowKey(s.Item.PR), !s.Hidden
	return m.prMarkCmd("", "", false, func(st prLinkStore) error { return st.SetHidden(key, on) }), true
}

// prRunUnlink leaves a tombstone, so neither the name nor a checkout links
// the PR again; other PRs on the same session keep it.
func prRunUnlink(m *Model, s prRowState) (tea.Cmd, bool) {
	key := list.RowKey(s.Item.PR)
	return m.prMarkCmd(prUnlinkedText, prUnlinkedText, false, func(st prLinkStore) error { return st.SetLink(key, "") }), true
}

func prNoLink(s prRowState) string {
	if !s.Row {
		return ""
	}
	return prNoLinkText
}
