package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
)

// prFeedback is what a read shows while it runs and when it answers. The
// clock is prr's: on for the periodic update, r and a checks read, off for
// session scans and the re-reads after a write.
type prFeedback int

const (
	prQuiet prFeedback = iota
	prClock
	prRefreshed
)

const (
	prClockEvery   = 100 * time.Millisecond
	prTrackTimeout = 2 * time.Minute
)

var (
	prClockFrames      = []string{"🕐", "🕑", "🕒", "🕓", "🕔", "🕕", "🕖", "🕗", "🕘", "🕙", "🕚", "🕛"}
	prClockFramesASCII = []string{"|", "/", "-", `\`}
	prClockTick        = tea.Tick
)

// prClockMsg carries the chain's generation, so a tick of a chain that
// lapsed can never run beside the one that replaced it.
type prClockMsg struct{ gen uint64 }

type prTrackedMsg struct {
	gen, id uint64
	done    string
	err     error
	// prefix opens the error text; the error itself stays unwrapped, so
	// prErrText still finds the exec.Error under it.
	prefix string
	// write is set on a GitHub write: its result also frees the row and
	// starts the reads that follow it.
	write *prTarget
}

func (m *Model) prSay(text string) { m.workspace.pr.list.SetStatus(list.OneLine(text)) }

// prStatusReset runs on entering and leaving: a read of the last visit is
// fenced by the generation, so its answer never ends this visit's count.
func (m *Model) prStatusReset() {
	pr := &m.workspace.pr
	pr.inflight, pr.reading, pr.clockFrame, pr.reloadSeq = 0, 0, 0, 0
	pr.clockGen++
	pr.list.SetClock("")
	pr.list.SetStatus("")
}

func (m *Model) prSayLateError() {
	pr := &m.workspace.pr
	if pr.lateError != "" {
		m.prSay(pr.lateError)
		pr.lateError = ""
	}
}

func (m *Model) prClockStart() tea.Cmd {
	pr := &m.workspace.pr
	pr.inflight++
	if pr.inflight > 1 {
		return nil
	}
	pr.clockGen++
	pr.clockFrame = 0
	pr.list.SetClock(m.prClockFace())
	return m.prClockTickCmd()
}

func (m *Model) prClockStop() {
	pr := &m.workspace.pr
	pr.inflight = max(0, pr.inflight-1)
	if pr.inflight == 0 {
		pr.list.SetClock("")
	}
}

func (m *Model) prClockTickCmd() tea.Cmd {
	gen := m.workspace.pr.clockGen
	return prClockTick(prClockEvery, func(time.Time) tea.Msg { return prClockMsg{gen: gen} })
}

func (m *Model) prClockTicked(msg prClockMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.clockGen || pr.inflight == 0 {
		return nil
	}
	pr.clockFrame++
	pr.list.SetClock(m.prClockFace())
	return m.prClockTickCmd()
}

func (m *Model) prClockFace() string {
	frames := prClockFramesASCII
	if m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced {
		frames = prClockFrames
	}
	return frames[m.workspace.pr.clockFrame%len(frames)]
}

// prRefresh is r: it loads the config again, so a repo edit applies without
// leaving the view, and then reads everything. A first load still in flight
// counts as a refresh, as the poller does not exist yet.
func (m *Model) prRefresh() tea.Cmd {
	pr := &m.workspace.pr
	if pr.inflight > 0 || pr.reading > 0 || (pr.poller == nil && !pr.cfgFailed) {
		m.prSay("already refreshing")
		return nil
	}
	start, load := m.prClockStart(), m.prConfigCmd(true)
	pr.reloadSeq = pr.cfgSeq
	return tea.Batch(start, load)
}

// prConfigArrived drops every answer but the latest request's, before any
// other handling, so an older success never replaces a newer failure.
func (m *Model) prConfigArrived(msg prConfigMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		m.prKeepStore(msg)
		return nil
	}
	holds := msg.reload && msg.seq == pr.reloadSeq
	if holds {
		pr.reloadSeq = 0
	}
	switch {
	case msg.seq != pr.cfgSeq:
		if holds {
			m.prClockStop()
		}
		return nil
	case msg.reload:
		if !holds {
			return nil
		}
		return m.prConfigReloaded(msg)
	case pr.ticking:
		return nil
	}
	return m.prConfigLoaded(msg)
}

// prKeepStore keeps the store a dropped answer opened while none is held: its
// open already moved a corrupt file aside, so the next visit uses it and says
// the warning a second open would no longer find.
func (m *Model) prKeepStore(msg prConfigMsg) {
	pr := &m.workspace.pr
	if pr.store != nil || msg.store == nil {
		return
	}
	pr.store, pr.links, pr.hidden = msg.store, msg.links, msg.hidden
	if msg.storeErr != nil {
		pr.lateStateWarn = list.OneLine(prFirstLine(msg.storeErr.Error()))
	}
}

// prConfigReloaded answers r. The read it starts takes over the clock count
// r took before the count is released, so the face never blinks off.
func (m *Model) prConfigReloaded(msg prConfigMsg) tea.Cmd {
	pr := &m.workspace.pr
	if !m.prApplyConfig(msg) {
		m.prClockStop()
		m.prSay("error: " + pr.banner.Err)
		return nil
	}
	read := m.prFetchCmd(true, prRefreshed)
	m.prClockStop()
	if pr.ticking {
		return read
	}
	pr.ticking = true
	return tea.Batch(read, m.prTickCmd())
}

func (m *Model) prFetchCmd(full bool, fb prFeedback) tea.Cmd {
	pr := &m.workspace.pr
	p, gen, now := pr.poller, pr.gen, prNow()
	if p == nil {
		return nil
	}
	pr.reading++
	clock, user := fb != prQuiet, fb == prRefreshed
	var start tea.Cmd
	if clock {
		start = m.prClockStart()
	}
	return tea.Batch(start, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prFetchTimeout)
		defer cancel()
		res, err := p.Refresh(ctx, now, full)
		return prFetchMsg{gen: gen, poller: p, res: res, err: err, clock: clock, user: user}
	})
}

// prReadAnswered ends the read's count and says how an r went; the periodic
// update leaves the status text alone.
func (m *Model) prReadAnswered(msg prFetchMsg) {
	pr := &m.workspace.pr
	pr.reading = max(0, pr.reading-1)
	if msg.clock {
		m.prClockStop()
	}
	switch {
	case !msg.user:
	case msg.err != nil:
		m.prSay("error: " + prFirstLine(msg.err.Error()))
	default:
		m.prSay(fmt.Sprintf("refreshed %s, %d PRs", prNow().Format("15:04"), len(msg.res.Others)+len(msg.res.Own)))
	}
}

// prTrack is prr's track: the busy text now, and the done text or the error
// when run returns. Only the latest action says its done text, as in prr.
func (m *Model) prTrack(busy, done string, run func(ctx context.Context) error) tea.Cmd {
	return m.prTrackWrite(busy, done, nil, run)
}

// prTrackWrite is prTrack for a GitHub write on target.
func (m *Model) prTrackWrite(busy, done string, target *prTarget, run func(ctx context.Context) error) tea.Cmd {
	pr := &m.workspace.pr
	m.prSay(busy)
	pr.trackSeq++
	gen, id := pr.gen, pr.trackSeq
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), prTrackTimeout)
		defer cancel()
		return prTrackedMsg{gen: gen, id: id, done: done, err: run(ctx), write: target}
	}
}

func (m *Model) prTracked(msg prTrackedMsg) tea.Cmd {
	pr := &m.workspace.pr
	text := msg.done
	if msg.err != nil {
		text = "error: " + msg.prefix + prErrText(msg.err)
	}
	switch {
	case msg.err == nil && msg.done == "":
	case msg.gen == pr.gen && pr.on:
		if msg.err != nil || msg.id == pr.trackSeq {
			m.prSay(text)
		}
	case msg.err == nil:
	case pr.on:
		m.prSay(text)
	default:
		pr.lateError = text
	}
	if msg.write == nil {
		return nil
	}
	return m.prWriteSettled(msg)
}

// prErrText never uses an exec.Error's own text, which carries the whole
// argv: a GraphQL query or a review body would fill the status line.
func prErrText(err error) string {
	for _, sentinel := range []error{github.ErrNotInstalled, github.ErrNotAuthenticated, github.ErrRateLimited, github.ErrOffline} {
		if errors.Is(err, sentinel) {
			return sentinel.Error()
		}
	}
	var ee *exec.Error
	if !errors.As(err, &ee) {
		return prFirstLine(err.Error())
	}
	if s := prFirstLine(ee.Stderr); s != "" {
		return s
	}
	if ee.Err != nil {
		return prFirstLine(ee.Err.Error())
	}
	return "command failed"
}
