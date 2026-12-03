package ui

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	prStaleWrite    = "data is stale: wait for a refresh"
	prStaleCancel   = "confirm cancelled: data is stale"
	prChanged       = "confirm cancelled: PR changed"
	prDraftNA       = "draft: not available"
	prNotOpen       = "PR is not open"
	prNoFailed      = "no failed checks"
	prNoRerunnable  = "no re-runnable failed checks"
	prNoRepoInfo    = "repo merge settings not loaded yet, refresh first"
	prNoRerunIDs    = "merge: no re-runnable failed checks, not merged"
	prEmptyBody     = "request changes: message is empty"
	prRerunLabel    = "Re-run CI"
	prRerunOnlyNote = "; f re-runs only, then merge again when the checks pass"
)

type prWriteKind string

const (
	prWriteApprove        prWriteKind = "approve"
	prWriteRequestChanges prWriteKind = "request_changes"
	prWriteReRequest      prWriteKind = "re_request"
	prWriteMerge          prWriteKind = "merge"
	prWriteRerun          prWriteKind = "rerun"
	prWriteClose          prWriteKind = "close"
)

var prWriteKinds = map[string]prWriteKind{
	"a": prWriteApprove, "C": prWriteRequestChanges, "R": prWriteReRequest,
	"m": prWriteMerge, "f": prWriteRerun, "x": prWriteClose,
}

// prWriteStep is one call a write makes, in order.
type prWriteStep int

const (
	prStepRerunFailed prWriteStep = iota
	prStepMerge
)

// prWrite is everything a write acts on, captured when its card opens: the
// row, the head it was read at, and the plan its line showed. Nothing of it
// is read from the cursor or the list again.
type prWrite struct {
	Key, RowKey, Head string
	Kind              prWriteKind
	Repo              string
	Number            int
	// Ref is owner/name#number as the busy and done texts name it.
	Ref  string
	View list.View
	Item classify.Item
	// Mine is whether I wrote the PR.
	Mine bool
	// Body is the review body of a request for changes.
	Body string
	// Mode picks which of Reviewers a re-request sends.
	Mode      classify.ReReviewMode
	Reviewers [3][]classify.Reviewer
	// Plan is the merge, RunIDs the runs a re-run sends and Steps what the
	// write does, in order.
	Plan   github.MergePlan
	RunIDs []int64
	Steps  []prWriteStep
}

// Targets are the reviewers the re-request sends in its mode.
func (w prWrite) Targets() []classify.Reviewer { return w.Reviewers[w.Mode] }

// prWriteEnv is what the gates read besides the row: how fresh the data is,
// the config and the repo's merge settings.
type prWriteEnv struct {
	Stale, Unreadable bool
	Login             string
	Cfg               prconfig.Config
	Info              github.RepoInfo
	Known             bool
}

func (m *Model) prWriteEnvFor(p domain.PR) prWriteEnv {
	pr := &m.workspace.pr
	info, known := pr.repos[p.Repo]
	login := pr.login
	if login == "" {
		login = pr.cfg.Login
	}
	return prWriteEnv{Stale: pr.banner.Stale, Unreadable: pr.unreadable[list.RowKey(p)], Login: login, Cfg: pr.cfg, Info: info, Known: known}
}

// prStateOfRow is the state a write on this row is gated by.
func (m *Model) prStateOfRow(view list.View, item classify.Item) prRowState {
	return prRowState{
		View: view, Row: true, Item: item, Draft: item.PR.IsDraft, Open: prIsOpen(item.PR.State),
		ReadOnly: m.workspace.pr.cfg.ReadOnly, Env: m.prWriteEnvFor(item.PR),
	}
}

// prGate is prr's writeAction: the gates in its order, each the whole
// feedback. It returns the refusal, or the write for the card to open. A
// write under read_only, on a row with a write in flight, on no row or for a
// key that is no write comes back empty and silent.
func prGate(key string, s prRowState) (prWrite, string) {
	kind, ok := prWriteKinds[key]
	if !ok || !s.Row || s.ReadOnly || s.Busy {
		return prWrite{}, ""
	}
	pr := s.Item.PR
	ref := list.OneLine(pr.Repo) + "#" + strconv.Itoa(pr.Number)
	switch {
	case s.View != list.Others && kind == prWriteApprove:
		return prWrite{}, "approve is for others' PRs"
	case s.View != list.Others && kind == prWriteRequestChanges:
		return prWrite{}, "request changes is for others' PRs"
	case s.View != list.Own && kind == prWriteReRequest:
		return prWrite{}, "re-request is for my PRs"
	case (kind == prWriteReRequest || kind == prWriteMerge) && s.Draft:
		return prWrite{}, prDraftNA
	case s.Env.Stale:
		return prWrite{}, prStaleWrite
	case s.Env.Unreadable:
		return prWrite{}, "could not re-read " + ref + ": writes on it wait for a read"
	}
	rules := s.Env.Cfg.Rules()
	rules.Login = s.Env.Login
	w := prWrite{
		Key: key, RowKey: list.RowKey(pr), Head: pr.HeadOID, Kind: kind, Repo: pr.Repo, Number: pr.Number,
		Ref: ref, View: s.View, Item: s.Item, Mine: rules.IsMe(pr.Author),
	}
	switch kind {
	case prWriteRequestChanges:
		if w.Body = action.RequestChangesBody(s.Env.Cfg, pr); strings.TrimSpace(w.Body) == "" {
			return prWrite{}, prEmptyBody
		}
	case prWriteReRequest:
		for mode := classify.ReReviewHumans; mode <= classify.ReReviewBots; mode++ {
			w.Reviewers[mode] = classify.ReReviewTargets(pr, rules, mode)
		}
		if len(w.Reviewers[classify.ReReviewHumansAndBots]) == 0 {
			return prWrite{}, action.NoReviewers
		}
	case prWriteRerun:
		plan := domain.PlanRerunFailed(pr.Checks)
		switch {
		case plan.Failed == 0:
			return prWrite{}, prNoFailed
		case len(plan.Runs) == 0:
			return prWrite{}, prNoRerunnable
		}
		w.RunIDs, w.Steps = plan.Runs, []prWriteStep{prStepRerunFailed}
	case prWriteClose:
		if !prIsOpen(pr.State) {
			return prWrite{}, prNotOpen
		}
	case prWriteMerge:
		if !s.Env.Known {
			return prWrite{}, prNoRepoInfo
		}
		repo, _ := s.Env.Cfg.RepoByName(pr.Repo)
		plan, err := github.PlanMerge(s.Env.Info, pr.BaseRef, s.Env.Cfg.EffectiveMergeMode(pr.Repo), repo.MergeMethod)
		if err != nil {
			return prWrite{}, "merge: " + list.OneLine(prFirstLine(err.Error()))
		}
		w.Plan, w.RunIDs = plan, domain.PlanRerunFailed(pr.Checks).Runs
		w.Steps, _ = prMergeSteps(plan, w.RunIDs, false)
	}
	return w, ""
}

// prMergeSteps is what a merge does. With the re-run asked it re-runs the
// failed runs, and merges after them only on the merge queue: off it,
// --auto merges a clean PR at once, before the re-runs finish, so the
// merge is left for a second press.
func prMergeSteps(plan github.MergePlan, runs []int64, rerun bool) ([]prWriteStep, string) {
	switch {
	case !rerun:
		return []prWriteStep{prStepMerge}, ""
	case len(runs) == 0:
		return nil, prNoRerunIDs
	case plan.Queue:
		return []prWriteStep{prStepRerunFailed, prStepMerge}, ""
	}
	return []prWriteStep{prStepRerunFailed}, ""
}

// prOpenWrite is a write key on the selected row: the gates, then the card.
// y hands the captured write to run, which is the executor.
func (m *Model) prOpenWrite(key string, run func(prWrite) tea.Cmd) tea.Cmd {
	w, why := prGate(key, m.prRowState())
	if why != "" {
		m.prSay(why)
	}
	if w.Kind == "" {
		return nil
	}
	return m.prOpenConfirm(m.prWriteCard(w, run))
}

// prWriteCardState is an open write card: the write it holds, which a key
// or a refresh may change, and the visit it belongs to.
type prWriteCardState struct {
	m   *Model
	w   prWrite
	run func(prWrite) tea.Cmd
	gen uint64
	// cfg is the config the write was planned under, and cfgAuto the auto mode
	// that config gave it before any t: a reload that changes what the plan
	// came from cancels the card.
	cfg     prconfig.Config
	cfgAuto bool
}

func (m *Model) prWriteCard(w prWrite, run func(prWrite) tea.Cmd) prConfirm {
	st := &prWriteCardState{m: m, w: w, run: run, gen: m.workspace.pr.gen, cfg: m.workspace.pr.cfg, cfgAuto: w.Plan.Auto}
	c := prConfirm{Kind: ConfirmY, Run: func() tea.Cmd { return st.start(st.w) }, Refresh: st.refresh}
	st.paint(&c)
	return c
}

// start hands the write on, unless the visit it was opened in is over. Under
// read_only it sends nothing and says nothing, whatever refreshed the card.
func (st *prWriteCardState) start(w prWrite) tea.Cmd {
	pr := &st.m.workspace.pr
	if pr.cfg.ReadOnly {
		return nil
	}
	if st.gen != pr.gen || !pr.on {
		st.m.reportWarn("the PR view changed: nothing was sent")
		return nil
	}
	return st.run(w)
}

// paint writes the card's line, preview, keys and footer from the write it
// holds, which is all it reads.
func (st *prWriteCardState) paint(c *prConfirm) {
	w := st.w
	pr := w.Item.PR
	c.Preview, c.Keys, c.NoRun = nil, nil, false
	yes := [2]string{"y", "confirm"}
	cancel := [2]string{"n/esc", "cancel"}
	hints := func(mid ...[2]string) [][2]string {
		out := [][2]string{yes, cancel}
		if c.NoRun {
			out = [][2]string{cancel}
		}
		return append(out, mid...)
	}
	switch w.Kind {
	case prWriteApprove:
		c.Text = action.ApproveLine(w.Item)
		c.Hints = hints()
	case prWriteRequestChanges:
		c.Text, c.Preview = action.RequestChangesLine(pr), strings.Split(w.Body, "\n")
		yes[1] = "post"
		c.Hints = hints()
	case prWriteReRequest:
		targets := w.Targets()
		c.Text, c.NoRun = action.ReRequestLine(pr, targets, w.Mode), len(targets) == 0
		c.Keys = []prConfirmKey{{Key: "b", Label: "mode", Run: st.cycle}}
		c.Hints = hints([2]string{"b", "mode"})
	case prWriteRerun:
		c.Text = action.RerunLine(pr)
		c.Hints = hints()
	case prWriteClose:
		c.Text = action.CloseLine(pr)
		c.Hints = hints()
	case prWriteMerge:
		st.paintMerge(c)
	}
}

func (st *prWriteCardState) paintMerge(c *prConfirm) {
	w := st.w
	c.Text = action.MergeLine(w.Item.PR, w.Plan, w.Mine)
	c.Hints = [][2]string{{"y", "merge"}}
	if len(w.RunIDs) > 0 {
		label := prRerunLabel + " + merge"
		if !w.Plan.Queue {
			label = prRerunLabel
			c.Text += prRerunOnlyNote
		}
		c.Keys = append(c.Keys, prConfirmKey{Key: "f", Label: label, Run: st.rerun})
		c.Hints = append(c.Hints, [2]string{"f", label})
	}
	c.Keys = append(c.Keys, prConfirmKey{Key: "t", Label: "mode", Run: st.toggle})
	c.Hints = append(c.Hints, [2]string{"t", "mode"}, [2]string{"n/esc", "cancel"})
}

func (st *prWriteCardState) cycle(c *prConfirm) tea.Cmd {
	st.w.Mode = (st.w.Mode + 1) % (classify.ReReviewBots + 1)
	st.paint(c)
	return nil
}

func (st *prWriteCardState) toggle(c *prConfirm) tea.Cmd {
	st.w.Plan.Auto = !st.w.Plan.Auto
	st.paint(c)
	return nil
}

// rerun is f on the merge card: it confirms the re-run itself, with the
// merge after it only on the merge queue.
func (st *prWriteCardState) rerun(c *prConfirm) tea.Cmd {
	steps, why := prMergeSteps(st.w.Plan, st.w.RunIDs, true)
	if why != "" {
		st.m.prSay(why)
		return nil
	}
	w := st.w
	w.Steps = steps
	c.Done = true
	return st.start(w)
}

// refresh is prr's refreshConfirm: the card is rebuilt from the row it
// captured, or dropped when the data is stale or the PR is no longer what
// it asked about. The cursor is never read.
func (st *prWriteCardState) refresh(c *prConfirm) (bool, string) {
	pr := &st.m.workspace.pr
	switch {
	case st.gen != pr.gen || !pr.on || pr.cfg.ReadOnly:
		return true, ""
	case pr.banner.Stale:
		return true, prStaleCancel
	}
	item, onlyH, found := pr.list.Find(st.w.View, st.w.RowKey)
	switch {
	case !found || (onlyH && !pr.list.ShowHidden()):
		return true, prChanged
	case pr.unreadable[st.w.RowKey]:
		return true, prStaleCancel
	}
	w, why := prGate(st.w.Key, st.m.prStateOfRow(st.w.View, item))
	reloaded := !reflect.DeepEqual(st.cfg, pr.cfg)
	switch {
	case reloaded && (why != "" || w.Kind == "" || !st.plannedTheSameAs(w)):
		return true, prStaleCancel
	case why != "" || w.Kind == "" || (prWriteSendsHead(w.Kind) && w.Head != st.w.Head):
		return true, prChanged
	}
	st.cfg, st.cfgAuto = pr.cfg, w.Plan.Auto
	w.Mode, w.Plan.Auto = st.w.Mode, st.w.Plan.Auto
	st.w = w
	st.paint(c)
	return false, ""
}

// plannedTheSameAs is whether the write the new config gives is the one the
// card holds in everything the config decides: the body, the merge method and
// mode, who the PR is mine to, and the reviewers each mode asks.
func (st *prWriteCardState) plannedTheSameAs(w prWrite) bool {
	return w.Body == st.w.Body && w.Mine == st.w.Mine && w.Plan.Method == st.w.Plan.Method &&
		w.Plan.Queue == st.w.Plan.Queue && w.Plan.Auto == st.cfgAuto && reflect.DeepEqual(w.Reviewers, st.w.Reviewers)
}

// prWriteSendsHead is the writes pinned to the head they were read at, which
// a head that moved cancels rather than moves.
func prWriteSendsHead(k prWriteKind) bool {
	return k != prWriteReRequest && k != prWriteClose
}

// prRefreshCards runs after the list took new data.
func (m *Model) prRefreshCards() {
	for _, s := range slices.Clone(m.surfaces) {
		card, ok := s.(*prConfirmSurface)
		if !ok || card.c.Refresh == nil {
			continue
		}
		drop, say := card.c.Refresh(&card.c)
		if !drop {
			continue
		}
		m.prDropSurface(card)
		if say != "" {
			m.prSay(say)
		}
		if card.c.Cancel != nil {
			card.c.Cancel()
		}
	}
}
