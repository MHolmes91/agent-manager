package ui

import (
	"context"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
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
	// ticking is set while this generation's tick chain is live; it keeps a
	// second config answer of the same generation from starting another.
	ticking bool
	// others and own are the last good rows, re-sent under an error banner
	// because SetData replaces the rows with whatever it is given.
	others, own []classify.Item
	banner      list.Banner
	// heads are the checkouts of the last scan, matched against every
	// fetch so a link survives until the next scan answers.
	heads []link.Head
	// reviewing is the generation whose diff review is still running, so a
	// second press does not race the first to the review screen.
	reviewing uint64
}

type prFetchMsg struct {
	gen uint64
	res refresh.Result
	err error
}

type prTickMsg struct{ gen uint64 }

type prConfigMsg struct {
	gen uint64
	cfg prconfig.Config
	err error
}

const prFetchTimeout = 2 * time.Minute

var (
	prNow        = time.Now
	prConfigPath = prconfig.DefaultPath
	prTick       = tea.Tick
	prNewPoller  = func(cfg prconfig.Config) *refresh.Poller {
		run := exec.OS{}
		return refresh.NewPoller(github.NewReader(run), run, cfg)
	}
)

// prActive is false while a session is focused, so a notification click
// that focuses one under the PR view paints the real rail again.
func (m *Model) prActive() bool {
	return m.workspace.pr.on && m.base == baseList && !m.focused()
}

func (m *Model) prCanEnter() bool {
	return m.base == baseList && len(m.surfaces) == 0 && !m.rail.Busy() &&
		!m.effects.Quitting && !m.startup.Booting && m.layout.width > 0
}

func (m *Model) prEnter() tea.Cmd {
	if m.workspace.pr.list == nil {
		m.workspace.pr.list = list.New(m.prOptions(), m.prPalette())
	}
	m.workspace.pr.on = true
	m.workspace.pr.gen++
	m.workspace.pr.ticking = false
	m.workspace.pr.savedFrame = m.layout.displayedRail
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
	return tea.Batch(m.prConfigCmd(), m.prHeadsCmd())
}

func (m *Model) prLeave() {
	m.workspace.pr.on = false
	m.workspace.pr.gen++
	m.workspace.pr.ticking = false
	m.layout.displayedRail = m.workspace.pr.savedFrame
	m.workspace.pr.savedFrame = uirail.Frame{}
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
}

// prKey sits before the real rail: it enters the view, and inside it takes
// every key, so none reaches a rail action on the hidden selection.
func (m *Model) prKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	name := keybind.Normalize(msg.String())
	action, _ := m.services.listKeys.ActionFor(name)
	if !m.prActive() {
		if action == keybind.PRView && m.prCanEnter() {
			return m.prEnter(), true
		}
		return nil, false
	}
	m.takeForeground()
	l := m.workspace.pr.list
	switch {
	case name == "esc" || action == keybind.PRView:
		m.prLeave()
	case action == keybind.Help:
		m.openHelp()
	case action == keybind.Settings:
		return m.openSettings(), true
	case action == keybind.Messages:
		m.openNotices("")
	case action == keybind.Quit:
		_, cmd := m.requestQuit()
		return cmd, true
	case action == keybind.Resize:
		_, cmd := m.enterResizeMode()
		return cmd, true
	case action == keybind.Up:
		l.Key("up")
	case action == keybind.Down:
		l.Key("down")
	case action == keybind.Open || action == keybind.Attach:
		if l.Key("enter").Intent == list.Open {
			return m.prOpen(), true
		}
	case action == keybind.Review:
		if l.Key("ctrl+r").Intent == list.Review {
			return m.prReviewCmd(), true
		}
	default:
		switch l.Key(name).Intent {
		case list.Refresh:
			return m.prRefreshCmd(), true
		case list.Open:
			return m.prOpen(), true
		case list.Review:
			return m.prReviewCmd(), true
		}
	}
	return nil, true
}

func (m *Model) prConfigCmd() tea.Cmd {
	gen, path := m.workspace.pr.gen, prConfigPath
	return func() tea.Msg {
		cfg, err := prconfig.Load(path())
		return prConfigMsg{gen: gen, cfg: cfg, err: err}
	}
}

// prRefreshCmd forces a full read, or loads the config again when the last
// load failed and there is no poller to read with. The new load takes a new
// generation so an answer still in flight cannot start a second tick chain.
func (m *Model) prRefreshCmd() tea.Cmd {
	if m.workspace.pr.poller == nil && m.workspace.pr.cfgFailed {
		m.workspace.pr.gen++
		m.workspace.pr.ticking = false
		return m.prConfigCmd()
	}
	return m.prFetchCmd(true)
}

func (m *Model) prFetchCmd(full bool) tea.Cmd {
	p, gen, now := m.workspace.pr.poller, m.workspace.pr.gen, prNow()
	if p == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prFetchTimeout)
		defer cancel()
		res, err := p.Refresh(ctx, now, full)
		return prFetchMsg{gen: gen, res: res, err: err}
	}
}

func (m *Model) prTickCmd() tea.Cmd {
	gen := m.workspace.pr.gen
	return prTick(m.workspace.pr.poller.Interval(), func(time.Time) tea.Msg { return prTickMsg{gen: gen} })
}

func (m *Model) routePRMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	pr := &m.workspace.pr
	switch msg := msg.(type) {
	case prConfigMsg:
		if msg.gen != pr.gen || !pr.on || pr.ticking {
			return m, nil, true
		}
		return m, m.prConfigLoaded(msg), true
	case prFetchMsg:
		if msg.gen != pr.gen || !pr.on {
			return m, nil, true
		}
		return m, m.prFetched(msg), true
	case prHeadsMsg:
		m.prHeadsArrived(msg)
		return m, nil, true
	case prDiffMsg:
		return m, m.prDiffArrived(msg), true
	case prTickMsg:
		if msg.gen != pr.gen || !pr.on || pr.poller == nil {
			return m, nil, true
		}
		// A session focused over the view hides it: the chain stays armed,
		// but no GraphQL points go on rows nobody sees.
		if !m.prActive() {
			return m, m.prTickCmd(), true
		}
		return m, tea.Batch(m.prFetchCmd(false), m.prTickCmd()), true
	}
	return nil, nil, false
}

func (m *Model) prConfigLoaded(msg prConfigMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.err != nil {
		pr.poller, pr.cfg, pr.cfgFailed = nil, prconfig.Config{}, true
		pr.others, pr.own = nil, nil
		pr.banner = list.Banner{Err: prConfigBanner(msg.err)}
		m.prSetData()
		return nil
	}
	pr.cfgFailed = false
	if pr.poller == nil || !reflect.DeepEqual(pr.cfg, msg.cfg) {
		pr.poller, pr.cfg = prNewPoller(msg.cfg), msg.cfg
	}
	pr.list.SetOptions(m.prOptions())
	pr.ticking = true
	return tea.Batch(m.prFetchCmd(false), m.prTickCmd())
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
	if msg.err != nil {
		pr.banner = list.Banner{Err: prFirstLine(msg.err.Error()), Stale: len(pr.others)+len(pr.own) > 0}
	} else {
		pr.others, pr.own = msg.res.Others, msg.res.Own
		pr.banner = list.Banner{Warnings: msg.res.Warnings}
	}
	m.prSetData()
	return m.prHeadsCmd()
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
	if isLeftPress(msg) && inList && l.Click(msg.X-1, msg.Y-y0, prNow()).Intent == list.Open {
		return m, m.prOpen(), true
	}
	return m, nil, true
}

func (m *Model) prOptions() list.Options {
	return list.Options{
		Emoji:     m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced,
		RepoCount: len(m.workspace.pr.cfg.Repos),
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
