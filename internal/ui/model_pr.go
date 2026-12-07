package ui

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	uitheme "github.com/YoanWai/agent-manager/internal/ui/theme"
	tea "github.com/charmbracelet/bubbletea"
)

// prState is the PR view. The real rail is never touched while it is on:
// the root paints the list in its column and routes its input here.
type prState struct {
	on         bool
	list       *list.List
	savedFrame uirail.Frame

	// gen fences every async answer: entering and leaving bump it, so a
	// result or tick of an earlier visit is dropped and its tick chain lapses.
	gen       uint64
	poller    *refresh.Poller
	cfg       prconfig.Config
	cfgFailed bool
	// cfgSeq numbers every config request of the visit, so only the latest
	// answer applies: an enter's load and r's reload can both be in flight.
	// reloadSeq is r's request while it holds a clock count, released once.
	cfgSeq, reloadSeq uint64
	// ticking is set while this generation's tick chain is live; it keeps a
	// second config answer of the same generation from starting another.
	ticking bool
	// others and own are the last good rows, re-sent under an error banner
	// because SetData replaces the rows with whatever it is given.
	others, own []classify.Item
	// login, repos and unreadable come with the last good read: who I am,
	// the merge settings of each repo, and the PRs, as owner/name#number,
	// that could not be read again. The write gates read them.
	login      string
	repos      map[string]github.RepoInfo
	unreadable map[string]bool
	banner     list.Banner
	// heads are the checkouts of the last scan, matched against every
	// fetch so a link survives until the next scan answers.
	heads []link.Head
	// store holds the links and handled marks, links is the last snapshot of
	// its links, and resolved, adopt and drop are the last resolution of the
	// rows against them. seen are the sessions that resolution used.
	store        prLinkStore
	pollerStore  prLinkStore
	links        map[string]string
	hidden       map[string]bool
	resolved     map[string]link.Resolution
	adopt        link.Adoptions
	drop         link.Drops
	seen         []link.Session
	resolvedOnce bool
	// writing is what a link write in flight carries, so the next resolve
	// does not send it again.
	writing   map[string]string
	stateWarn string
	// lateStateWarn is the warning of a store opened for a visit that ended
	// before its answer; the next visit says it.
	lateStateWarn string
	// reviewing is the generation whose diff review is still running, so a
	// second press does not race the first to the review screen.
	reviewing uint64
	// reviewPick is the repo pick a PR worktree review holds until it closes.
	reviewPick prReviewPick
	// review is the PR review open with no session, and reviewDone the
	// closed ones whose rows and worktree are still to clear.
	review     prSessionless
	reviewDone []prSessionless
	// round is the review round sent from a diff with no session, until it
	// is delivered or dropped.
	round prRound

	// inflight counts the work in flight that shows the clock, and reading
	// every poller read in flight, quiet or not, so r can tell one runs.
	inflight, reading int
	clockGen          uint64
	clockFrame        int
	trackSeq          uint64
	// lateError is a tracked action's error that answered while the view
	// was off; the next visit says it.
	lateError string
	// busy is the verb of the write in flight on each row, by row key: it
	// stays across visits, since the write does, and a second write on the
	// row waits for its result. rechecked are the rows whose checking merge
	// line was already read again, and targetErr the banner text a failed
	// read after a write set.
	busy      map[string]string
	rechecked map[string]bool
	targetErr string
	// awaitingSend are the prompts that wait for a session to be ready,
	// by session. sending is set while sendChain's tick chain is live;
	// leaving the view abandons them and lapses the chain.
	awaitingSend map[string]*prAwait
	sending      bool
	sendChain    uint64
	// spawnSeq numbers the space presses that start a session, so only the
	// latest clone check opens a form; spawnWatch follows that form.
	spawnSeq   uint64
	spawnWatch prSpawnWatch
	// checksSeq numbers the checks popups, so a read or tick of an earlier
	// one is never taken for the open one's.
	checksSeq uint64
	// refKey names the keys and layout refs was built for, so the footer
	// reference is built again only when a binding or the table changes.
	refKey string
	refs   [][]legendSection
	// follow is where the cursor goes once the rows have the PR of the agent
	// that was selected when P opened the view.
	follow prFollow
	// headsSeq counts the heads requests issued, across visits.
	headsSeq uint64
	// appliedHeadsSeq is the newest heads reply applied: an older one is a
	// scan of a checkout that may have moved since, and never replaces it.
	appliedHeadsSeq uint64
}

type prFetchMsg struct {
	gen uint64
	// poller is the one that read: a reload replaces it, and a read of the
	// one it replaced is dropped.
	poller      *refresh.Poller
	res         refresh.Result
	err         error
	clock, user bool
}

type prTickMsg struct{ gen uint64 }

type prConfigMsg struct {
	gen, seq uint64
	cfg      prconfig.Config
	err      error
	reload   bool
	// store is nil when the state could not be opened at all; storeErr with a
	// store means a file was moved aside and started empty.
	store    prLinkStore
	storeErr error
	links    map[string]string
	hidden   map[string]bool
}

const prFetchTimeout = 2 * time.Minute

var (
	prNow        = time.Now
	prConfigPath = prconfig.DefaultPath
	prTick       = tea.Tick
	prNewRunner  = func() exec.Runner { return exec.OS{} }
	prNewPoller  = func(cfg prconfig.Config, handled func(domain.PR) classify.Mark) *refresh.Poller {
		run := prNewRunner()
		return refresh.NewPoller(github.NewReader(run), run, cfg, refresh.WithHandled(handled))
	}
)

// prActive is false while a session is focused, so a notification click
// that focuses one under the PR view paints the real rail again.
func (m *Model) prActive() bool {
	return m.workspace.pr.on && m.base == baseList && !m.focused()
}

// prReadOnly is read_only, and also a config that did not load: the zeroed
// config a failed load leaves must never turn the writes back on.
func (m *Model) prReadOnly() bool {
	pr := &m.workspace.pr
	return pr.cfg.ReadOnly || pr.cfgFailed
}

func (m *Model) prCanEnter() bool {
	return m.base == baseList && len(m.surfaces) == 0 && !m.rail.Busy() &&
		!m.effects.Quitting && !m.startup.Booting && m.layout.width > 0
}

func (m *Model) prEnter() tea.Cmd {
	if m.workspace.pr.list == nil {
		m.workspace.pr.list = list.New(m.prOptions(), m.prPalette())
	}
	m.prRoundDrop(false)
	m.workspace.pr.on = true
	m.workspace.pr.gen++
	m.workspace.pr.follow = prFollow{}
	m.workspace.pr.ticking = false
	m.workspace.pr.stateWarn, m.workspace.pr.lateStateWarn = m.workspace.pr.lateStateWarn, ""
	m.workspace.pr.savedFrame = m.layout.displayedRail
	m.prStatusReset()
	m.prSayLateError()
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
	return tea.Batch(m.prConfigCmd(false), m.prHeadsCmd(), m.prSweepCmd())
}

func (m *Model) prLeave() {
	if m.workspace.pr.list.Searching() {
		m.workspace.pr.list.Key("enter")
	}
	m.prChecksDrop()
	m.prAbandonSends("left the PR view")
	m.prRoundDrop(false)
	m.workspace.pr.on = false
	m.workspace.pr.gen++
	m.workspace.pr.follow = prFollow{}
	m.workspace.pr.ticking = false
	m.prStatusReset()
	m.layout.displayedRail = m.workspace.pr.savedFrame
	m.workspace.pr.savedFrame = uirail.Frame{}
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
}

// prKey sits before the real rail: it enters the view, and inside it takes
// every key, so none reaches a rail action on the hidden selection. Every
// key clears the status line, as in prr, but one that does nothing puts it
// back. The keys it runs are prKeySpecs', the table the footer and the ?
// help read, and only while the footer would offer them.
func (m *Model) prKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	cmd, ok := m.prKeyPress(msg)
	if ok {
		// routePRMsg cannot hand back a command for a key it does not
		// claim, so the key clears a PR review the last key closed.
		cmd = tea.Batch(cmd, m.prReviewClear())
	}
	return cmd, ok
}

func (m *Model) prKeyPress(msg tea.KeyMsg) (tea.Cmd, bool) {
	name := keybind.Normalize(msg.String())
	action, _ := m.services.listKeys.ActionFor(name)
	if !m.prActive() {
		if action == keybind.PRView && m.prCanEnter() {
			if sess, ok := m.selected(); ok {
				return m.prEnterFor(sess), true
			}
			return m.prEnter(), true
		}
		return nil, false
	}
	m.workspace.pr.follow = prFollow{}
	m.takeForeground()
	l := m.workspace.pr.list
	if l.Searching() {
		return m.prTyping(msg, name), true
	}
	prev := l.Transient()
	l.SetStatus("")
	spec, ok := prSpecFor(prSpecs(), name, action)
	s := m.prRowState()
	s.Key, s.Action = name, action
	switch {
	case !ok:
		l.SetStatus(prev)
		return nil, true
	case !spec.works(s) && spec.Refuse != nil && spec.Refuse(s) != "":
		m.prSay(spec.Refuse(s))
		return nil, true
	case !spec.works(s):
		l.SetStatus(prev)
		return nil, true
	}
	cmd, did := spec.Run(m, s)
	if !did {
		l.SetStatus(prev)
	}
	return cmd, true
}

func (m *Model) prConfigCmd(reload bool) tea.Cmd {
	pr := &m.workspace.pr
	pr.cfgSeq++
	gen, seq, path, open := pr.gen, pr.cfgSeq, prConfigPath, m.prStateOpener()
	return func() tea.Msg {
		cfg, err := prconfig.Load(path())
		msg := prConfigMsg{gen: gen, seq: seq, cfg: cfg, err: err, reload: reload}
		msg.store, msg.storeErr = open()
		if msg.store != nil {
			msg.links, msg.hidden = msg.store.Links(), msg.store.Hidden()
		}
		return msg
	}
}

func (m *Model) prTickCmd() tea.Cmd {
	gen := m.workspace.pr.gen
	return prTick(m.workspace.pr.poller.Interval(), func(time.Time) tea.Msg { return prTickMsg{gen: gen} })
}

// routePRMsg is prRoute, then the checks popup following whatever the message
// did to the row it is pinned to.
func (m *Model) routePRMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	m.prPickFollow()
	m.prReviewFollow()
	model, cmd, ok := m.prRoute(msg)
	m.prRoundFollow()
	if !ok {
		return model, cmd, false
	}
	return model, tea.Batch(cmd, m.prChecksFollow(), m.prReviewClear()), true
}

func (m *Model) prRoute(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	pr := &m.workspace.pr
	switch msg := msg.(type) {
	case prChecksReadMsg, prChecksPollMsg, prChecksRereadMsg, prChecksWroteMsg:
		return m, m.prChecksRoute(msg), true
	case prConfigMsg:
		return m, m.prConfigArrived(msg), true
	case prClockMsg:
		return m, m.prClockTicked(msg), true
	case prTrackedMsg:
		return m, m.prTracked(msg), true
	case prRereadTickMsg:
		return m, m.prRereadTicked(msg), true
	case prRereadMsg:
		return m, m.prRereadAnswered(msg), true
	case prFetchMsg:
		if msg.gen != pr.gen || !pr.on {
			return m, nil, true
		}
		return m, m.prFetched(msg), true
	case prHeadsMsg:
		return m, m.prHeadsArrived(msg), true
	case prLinksMsg:
		m.prLinksArrived(msg)
		return m, nil, true
	case prMarkMsg:
		m.prMarked(msg)
		return m, nil, true
	case prDiffMsg:
		return m, m.prDiffArrived(msg), true
	case prSessionlessMsg:
		return m, m.prSessionlessArrived(msg), true
	case prSessionlessClearedMsg:
		m.prSessionlessCleared(msg)
		return m, nil, true
	case prSweepMsg:
		m.prSwept(msg)
		return m, nil, true
	case prSendTickMsg:
		return m, m.prSendTicked(msg), true
	case prReviewHeadsMsg:
		return m, m.prReviewHeadsArrived(msg), true
	case prSpawnReadyMsg:
		chain := pr.spawnWatch.chain
		cmd := m.prSpawnReady(msg)
		m.prRoundOpened(msg, chain)
		return m, cmd, true
	case prSpawnTickMsg:
		return m, m.prSpawnTicked(msg), true
	case prTickMsg:
		if msg.gen != pr.gen || !pr.on {
			return m, nil, true
		}
		// A reload that failed dropped the poller: the chain ends here, so
		// the next good config starts one.
		if pr.poller == nil {
			pr.ticking = false
			return m, nil, true
		}
		// A session focused over the view hides it: the chain stays armed,
		// but no GraphQL points go on rows nobody sees.
		if !m.prActive() {
			return m, m.prTickCmd(), true
		}
		return m, tea.Batch(m.prFetchCmd(false, prClock), m.prTickCmd()), true
	}
	return nil, nil, false
}

func (m *Model) prConfigLoaded(msg prConfigMsg) tea.Cmd {
	if !m.prApplyConfig(msg) {
		return nil
	}
	m.workspace.pr.ticking = true
	return tea.Batch(m.prFetchCmd(false, prClock), m.prTickCmd())
}

func (m *Model) prApplyConfig(msg prConfigMsg) bool {
	pr := &m.workspace.pr
	pr.store, pr.links, pr.hidden = msg.store, msg.links, msg.hidden
	if msg.storeErr != nil {
		pr.stateWarn = list.OneLine(prFirstLine(msg.storeErr.Error()))
	}
	if msg.err != nil {
		pr.poller, pr.cfg, pr.cfgFailed = nil, prconfig.Config{}, true
		pr.others, pr.own = nil, nil
		pr.banner = list.Banner{Err: prConfigBanner(msg.err)}
		m.prSetData()
		return false
	}
	pr.cfgFailed = false
	if pr.poller == nil || !reflect.DeepEqual(pr.cfg, msg.cfg) || pr.pollerStore != pr.store {
		pr.poller, pr.cfg, pr.pollerStore = prNewPoller(msg.cfg, prHandledFrom(pr.store)), msg.cfg, pr.store
	}
	pr.list.SetOptions(m.prOptions())
	m.prRefreshCards()
	return true
}

func prConfigBanner(err error) string {
	if errors.Is(err, prconfig.ErrNoRepos) || errors.Is(err, fs.ErrNotExist) {
		return `no PR repos configured: add [repos."owner/name"] with a path to ` + prConfigPath()
	}
	return prFirstLine(err.Error())
}

func prFirstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// prFetched scans the heads again after every fetch, since a session can
// check a PR out between two polls whether or not the read succeeded.
func (m *Model) prFetched(msg prFetchMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.poller != pr.poller {
		msg.user = false
		m.prReadAnswered(msg)
		return nil
	}
	m.prReadAnswered(msg)
	if msg.err != nil {
		pr.banner = list.Banner{Err: prFirstLine(msg.err.Error()), Stale: len(pr.others)+len(pr.own) > 0}
	} else {
		pr.takeRead(msg.res)
		pr.followFetched(msg.res)
		pr.banner = list.Banner{Warnings: msg.res.Warnings}
	}
	m.prSetData()
	return tea.Batch(m.prHeadsCmd(), m.prLinkCmd())
}

func (pr *prState) takeRead(res refresh.Result) {
	pr.others, pr.own = res.Others, res.Own
	pr.login, pr.repos, pr.unreadable = res.Login, res.Repos, res.Unreadable
}

// prMouse leaves the divider to the code that drags it and takes every
// other event, so a press beside the list never focuses the hidden
// selection and the wheel never moves the real rail.
func (m *Model) prMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd, bool) {
	if !m.prActive() || m.pressOnDivider(msg) {
		return nil, nil, false
	}
	split := m.layout.split
	l := m.workspace.pr.list
	if tea.MouseEvent(msg).IsWheel() {
		m.workspace.pr.follow = prFollow{}
		if !split.ResizeMode && !split.Dragging && !m.swallowsFlick(prNow()) {
			l.Wheel(presentation.WheelStep(msg))
		}
		return m, nil, true
	}
	if split.Dragging && msg.Action != tea.MouseActionPress {
		return nil, nil, false
	}
	if split.ResizeMode {
		return m, nil, true
	}
	if split.Dragging {
		m.exitResizeMode(split.Moved)
	}
	y0, y1 := m.bodyYRange()
	inList := msg.Y >= y0 && msg.Y < y1 && (m.prefs.fullLayout || msg.X < m.dividerX())
	if isLeftPress(msg) {
		m.workspace.pr.follow = prFollow{}
	}
	if isLeftPress(msg) && inList && l.Click(msg.X-1, msg.Y-y0, prNow()).Intent == list.Open {
		return m, m.prOpen(), true
	}
	return m, nil, true
}

func (m *Model) prOptions() list.Options {
	return list.Options{
		Emoji:     m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced,
		RepoCount: len(m.workspace.pr.cfg.Repos), CursorMarker: uiframe.CursorMarker,
	}
}

func (m *Model) prPalette() list.Palette {
	t := uitheme.Current()
	return list.Palette{
		Selected: t.Surface,
		Bright:   t.Bright, Text: t.Text, Dim: t.Dim, Subtle: t.Subtle, Accent: t.Accent, Accent2: t.Accent2,
		Working: t.Working, Waiting: t.Waiting, Errored: t.Errored, Idle: t.Idle,
	}
}
