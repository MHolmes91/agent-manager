package ui

import (
	"errors"
	"path/filepath"
	"slices"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prstate"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

// prLinkStore is the part of prstate.Store the view uses. Its methods do file
// I/O, so only a tea.Cmd calls the mutators.
type prLinkStore interface {
	Links() map[string]string
	SetLink(key, sessionID string) error
	DropSessions(ids ...string) error
	Handled() map[string]classify.Mark
	SetHandled(key string, m classify.Mark, on bool) error
	Hidden() map[string]bool
	SetHidden(key string, on bool) error
}

// prOpenStore is a seam: tests inject a temp dir or a fake.
var prOpenStore = func(dir string) (prLinkStore, error) {
	s, err := prstate.Open(dir)
	if s == nil {
		return nil, err
	}
	return s, err
}

// prLinksMsg answers a link write with the store's links after it.
type prLinksMsg struct {
	links map[string]string
	err   error
}

// prLinkSessionOf is the one place that says a session is running: the agent
// is alive unless its status is dead.
func prLinkSessionOf(s store.Session) link.Session {
	return link.Session{
		ID: s.ID, Name: s.Name, Status: s.Status, Archived: s.Archived,
		Running: s.Status != status.Dead, ParentID: s.ParentID,
	}
}

func (m *Model) prLinkSessions() []link.Session {
	out := make([]link.Session, 0, len(m.workspace.sessions))
	for _, s := range m.workspace.sessions {
		out = append(out, prLinkSessionOf(s))
	}
	return out
}

// prStateOpener returns the read that opens the state under the config dir, or reuses the store
// of an earlier visit so a corrupt file is reported once.
func (m *Model) prStateOpener() func() (prLinkStore, error) {
	existing, dir, open := m.workspace.pr.store, m.services.configDir, prOpenStore
	return func() (prLinkStore, error) {
		if existing != nil || dir == "" {
			return existing, nil
		}
		return open(filepath.Join(dir, "pr"))
	}
}

func prHandledFrom(st prLinkStore) func(domain.PR) classify.Mark {
	if st == nil {
		return nil
	}
	return func(p domain.PR) classify.Mark { return st.Handled()[list.RowKey(p)] }
}

func (m *Model) prAllPRs() []domain.PR {
	pr := &m.workspace.pr
	prs := make([]domain.PR, 0, len(pr.others)+len(pr.own))
	for _, items := range [][]classify.Item{pr.others, pr.own} {
		for _, item := range items {
			prs = append(prs, item.PR)
		}
	}
	return prs
}

// prResolve links every listed PR again from the cached links, sessions and
// heads. It does no I/O; prLinkCmd persists what it found.
func (m *Model) prResolve() {
	pr := &m.workspace.pr
	sessions := m.prLinkSessions()
	pr.resolved, pr.adopt, pr.drop = link.Resolve(m.prAllPRs(), pr.links, sessions, pr.heads)
	pr.seen, pr.resolvedOnce = sessions, true
}

// prSyncSessions runs from the frame, since a session poll reaches no PR
// message: it resolves again only when the sessions the view sees changed.
func (m *Model) prSyncSessions() {
	pr := &m.workspace.pr
	if pr.resolvedOnce && !slices.Equal(pr.seen, m.prLinkSessions()) {
		m.prSetData()
	}
}

func (m *Model) prSessions() map[string]list.SessionState {
	states := map[string]list.SessionState{}
	for key, r := range m.workspace.pr.resolved {
		if r.SessionID != "" {
			states[key] = r.State
		}
	}
	return states
}

// prLinkCmd persists the adoptions and drops the last resolve found. A drop
// waits for a non-empty session list, which a poll that has not answered
// yet would otherwise make look like every session was deleted.
func (m *Model) prLinkCmd() tea.Cmd {
	pr := &m.workspace.pr
	st := pr.store
	if st == nil {
		return nil
	}
	var adopt link.Adoptions
	for _, a := range pr.adopt {
		if pr.writing[a.Key] != a.SessionID {
			adopt = append(adopt, a)
		}
	}
	var drop link.Drops
	if len(m.workspace.sessions) > 0 {
		for _, id := range pr.drop {
			if pr.writing[prDropKey+id] == "" {
				drop = append(drop, id)
			}
		}
	}
	if len(adopt) == 0 && len(drop) == 0 {
		return nil
	}
	if pr.writing == nil {
		pr.writing = map[string]string{}
	}
	for _, a := range adopt {
		pr.writing[a.Key] = a.SessionID
	}
	for _, id := range drop {
		pr.writing[prDropKey+id] = id
	}
	return func() tea.Msg {
		var err error
		if len(drop) > 0 {
			err = st.DropSessions(drop...)
		}
		for _, a := range adopt {
			err = errors.Join(err, st.SetLink(a.Key, a.SessionID))
		}
		return prLinksMsg{links: st.Links(), err: err}
	}
}

const prDropKey = "drop:"

// prLinksArrived takes the store's links whatever the outcome, and draws
// without writing again: a write that failed is tried once more by the next
// fetch, not in a loop.
func (m *Model) prLinksArrived(msg prLinksMsg) {
	pr := &m.workspace.pr
	pr.writing = nil
	if msg.links != nil {
		pr.links = msg.links
	}
	if msg.err != nil {
		m.reportWarn("PR links: " + list.OneLine(prFirstLine(msg.err.Error())))
	}
	if pr.on && pr.resolvedOnce {
		m.prSetData()
	}
}
