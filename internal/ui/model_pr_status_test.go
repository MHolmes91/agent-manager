package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
)

func prAt(t *testing.T, at time.Time) {
	t.Helper()
	old := prNow
	prNow = func() time.Time { return at }
	t.Cleanup(func() { prNow = old })
}

// prBottom is the status line, with the clock face in front of it while one
// shows: the list pads a status to the bottom of the window, and paints a
// short body without padding when there is none.
func prBottom(m *Model) string {
	rows := strings.Split(prFrameText(m), "\n")
	if len(rows) < 30 {
		return ""
	}
	return strings.TrimSpace(rows[len(rows)-1])
}

func prClocks(msgs []tea.Msg) (n int) {
	for _, msg := range msgs {
		if _, ok := msg.(prClockMsg); ok {
			n++
		}
	}
	return n
}

func prClockOf(msgs []tea.Msg) prClockMsg {
	for _, msg := range msgs {
		if c, ok := msg.(prClockMsg); ok {
			return c
		}
	}
	return prClockMsg{}
}

func prWriteConfigFile(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(prConfigPath(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRKeyShowsTheClockWhileTheReadIsInFlight(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	m.prSay("an old message")
	_, cmd := m.handleKey(runeKey("r"))
	if cmd == nil {
		t.Fatal("r returned no command")
	}
	if got := prBottom(m); got != "🕐" {
		t.Fatalf("after r the status line is %q, want only the clock face", got)
	}
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	if got := prBottom(m); got != "🕐" {
		t.Fatalf("with the read in flight the status line is %q, want the clock", got)
	}
	if prMsgOf[prFetchMsg](t, cmd).user != true {
		t.Fatal("the read r started is not marked as the user's")
	}
}

func TestClockStopsWhenTheReadReturnsAndSaysRefreshed(t *testing.T) {
	prAt(t, time.Date(2026, 12, 2, 14, 2, 0, 0, time.Local))
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	_, cmd := m.handleKey(runeKey("r"))
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	fetch := prMsgOf[prFetchMsg](t, cmd)
	m.handleMsg(fetch)
	want := fmt.Sprintf("refreshed 14:02, %d PRs", len(fetch.res.Others)+len(fetch.res.Own))
	if got := prBottom(m); got != want {
		t.Fatalf("after the read the status line is %q, want %q", got, want)
	}
	if m.workspace.pr.inflight != 0 {
		t.Fatalf("inflight %d after the read, want 0", m.workspace.pr.inflight)
	}
	t.Run("an error is said once and kept in the banner", func(t *testing.T) {
		rd.mu.Lock()
		rd.err = errors.New("GitHub exploded\nsecond line")
		rd.mu.Unlock()
		_, cmd := m.handleKey(runeKey("r"))
		_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
		m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
		if got := prBottom(m); got != "error: acme/web: GitHub exploded" {
			t.Fatalf("a failed r says %q", got)
		}
		m.handleKey(runeKey("j"))
		if text := prFrameText(m); !strings.Contains(text, "error: acme/web: GitHub exploded") || strings.Contains(prBottom(m), "GitHub exploded") {
			t.Fatalf("after a key the error must stay in the banner only:\n%s", text)
		}
	})
}

func TestPeriodicUpdateShowsTheClockButNotATimeStatus(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	m.prSay("approved acme/web#101")
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	if got := prBottom(m); got != "🕐 approved acme/web#101" {
		t.Fatalf("during the periodic update the status line is %q, want the clock before the old text", got)
	}
	fetch := prMsgOf[prFetchMsg](t, cmd)
	if fetch.user || !fetch.clock {
		t.Fatalf("the periodic read: user %t clock %t, want false and true", fetch.user, fetch.clock)
	}
	m.handleMsg(fetch)
	if got := prBottom(m); got != "approved acme/web#101" {
		t.Fatalf("after the periodic update the status line is %q, want the old text untouched", got)
	}
}

func TestClockChainIsOneChainAndLapsesWhenIdle(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	_, cmd := m.handleKey(runeKey("r"))
	msgs := prRunAll(cmd)
	if n := prClocks(msgs); n != 1 {
		t.Fatalf("r started %d clock chains, want 1", n)
	}
	tick := prClockOf(msgs)
	var cfg prConfigMsg
	for _, msg := range msgs {
		if c, ok := msg.(prConfigMsg); ok {
			cfg = c
		}
	}
	_, cmd = m.handleMsg(cfg)
	rRead := prRunAll(cmd)
	if n := prClocks(rRead); n != 0 {
		t.Fatalf("the read after the config started %d more clock chains", n)
	}
	_, cmd = m.handleMsg(tick)
	next := prRunAll(cmd)
	if prClocks(next) != 1 || prBottom(m) != "🕑" {
		t.Fatalf("a clock tick: %d re-arms, face %q; want 1 and the second frame", prClocks(next), prBottom(m))
	}
	_, cmd = m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	tickRead := prRunAll(cmd)
	if n := prClocks(tickRead); n != 0 {
		t.Fatalf("a second read while the clock runs started %d chains", n)
	}
	for _, msgs := range [][]tea.Msg{rRead, tickRead} {
		for _, msg := range msgs {
			if f, ok := msg.(prFetchMsg); ok {
				m.handleMsg(f)
			}
		}
	}
	if got := prBottom(m); strings.Contains(got, "🕑") || strings.Contains(got, "🕐") {
		t.Fatalf("the clock still shows with nothing in flight: %q", got)
	}
	if _, cmd := m.handleMsg(prClockOf(next)); cmd != nil {
		t.Fatal("a clock tick with nothing in flight re-armed")
	}
	_, cmd = m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	if n := prClocks(prRunAll(cmd)); n != 1 {
		t.Fatalf("a read after the chain lapsed started %d chains, want 1", n)
	}
	if _, cmd := m.handleMsg(prClockOf(next)); cmd != nil {
		t.Fatal("a tick of the lapsed chain re-armed beside the new one")
	}
}

func TestClockUsesASCIIFramesInBasicGlyphMode(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	m.prefs.glyphMode = presentation.GlyphModeBasic
	_, cmd := m.handleKey(runeKey("r"))
	if got := prBottom(m); got != "|" {
		t.Fatalf("basic glyph mode face %q, want |", got)
	}
	var faces []string
	tick := prClockOf(prRunAll(cmd))
	for range 4 {
		_, cmd = m.handleMsg(tick)
		faces = append(faces, prBottom(m))
		tick = prClockOf(prRunAll(cmd))
	}
	if got := strings.Join(faces, " "); got != `/ - \ |` {
		t.Fatalf("basic frames %q, want / - \\ |", got)
	}
}

func TestSecondRWhileRefreshingSaysAlreadyRefreshing(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	_, first := m.handleKey(runeKey("r"))
	if _, cmd := m.handleKey(runeKey("r")); cmd != nil {
		t.Fatal("a second r while the first runs started more work")
	}
	if got := prBottom(m); got != "🕐 already refreshing" {
		t.Fatalf("the second r says %q", got)
	}
	_, cmd := m.handleMsg(prMsgOf[prConfigMsg](t, first))
	if _, again := m.handleKey(runeKey("r")); again != nil {
		t.Fatal("r while the read runs started more work")
	}
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if f, _ := rd.counts(); f != 2 {
		t.Fatalf("%d full reads, want the first load and one r", f)
	}
	t.Run("while the periodic update runs", func(t *testing.T) {
		_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
		if _, again := m.handleKey(runeKey("r")); again != nil || prBottom(m) != "🕐 already refreshing" {
			t.Fatalf("r during the update: cmd %t, status %q", again != nil, prBottom(m))
		}
		m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	})
	t.Run("while a quiet re-read runs", func(t *testing.T) {
		cmd := m.prFetchCmd(true, prQuiet)
		if _, again := m.handleKey(runeKey("r")); again != nil || prBottom(m) != "already refreshing" {
			t.Fatalf("r during a quiet read: cmd %t, status %q", again != nil, prBottom(m))
		}
		m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
		if _, again := m.handleKey(runeKey("r")); again == nil {
			t.Fatal("r after every read answered started nothing")
		}
	})
}

func TestRReloadsTheConfig(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	first := m.workspace.pr.poller
	reload := func() tea.Cmd {
		t.Helper()
		_, cmd := m.handleKey(runeKey("r"))
		_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
		return cmd
	}
	m.handleMsg(prMsgOf[prFetchMsg](t, reload()))
	if m.workspace.pr.poller != first {
		t.Fatal("r with an unchanged config rebuilt the poller")
	}
	prWriteConfigFile(t, prTestConfig+"[repos.\"acme/api\"]\npath = \"/tmp/acme-api\"\n")
	cmd := reload()
	if m.workspace.pr.poller == first || m.prOptions().RepoCount != 2 {
		t.Fatalf("r did not apply the edited config: repo count %d", m.prOptions().RepoCount)
	}
	if fetch := prMsgOf[prFetchMsg](t, cmd); !fetch.user {
		t.Fatal("the read after the reload is not the user's")
	}
	if n := prTicks(prRunAll(cmd)); n != 0 {
		t.Fatalf("the reload started %d tick chains beside the live one", n)
	}
}

func TestRWithAFailingConfigStopsTheClock(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	prWriteConfigFile(t, "login = [\n")
	_, cmd := m.handleKey(runeKey("r"))
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	if cmd != nil {
		t.Fatal("a failed reload started more work")
	}
	if m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("the clock still runs after a failed reload: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
	if text := prFrameText(m); !strings.Contains(text, "error: parse "+prConfigPath()) {
		t.Fatalf("the banner does not show the config error:\n%s", text)
	}
	if got := prBottom(m); !strings.HasPrefix(got, "error: parse ") {
		t.Fatalf("the failed r says %q", got)
	}
	t.Run("the chain lapses and a fixed config starts one", func(t *testing.T) {
		if _, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen}); cmd != nil {
			t.Fatal("a tick with no poller re-armed")
		}
		prWriteConfigFile(t, prTestConfig)
		_, cmd := m.handleKey(runeKey("r"))
		_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
		if n := prTicks(prRunAll(cmd)); n != 1 {
			t.Fatalf("the fixed config started %d tick chains, want 1", n)
		}
	})
}

func TestPRLeaveWhileAReadIsInFlightResetsTheClock(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	old := prMsgOf[prFetchMsg](t, cmd)
	m.handleKey(key("esc"))
	if m.workspace.pr.inflight != 0 || m.workspace.pr.reading != 0 {
		t.Fatalf("leaving kept inflight %d, reading %d", m.workspace.pr.inflight, m.workspace.pr.reading)
	}
	_, enter := m.handleKey(prToggleKey(m))
	if strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("entering again shows the clock of the last visit: %q", prBottom(m))
	}
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, enter))
	m.handleMsg(old)
	if got := prBottom(m); got != "🕐" || m.workspace.pr.inflight != 1 {
		t.Fatalf("a result of the last visit stopped this visit's clock: %q, inflight %d", got, m.workspace.pr.inflight)
	}
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if m.workspace.pr.inflight != 0 || prBottom(m) != "" {
		t.Fatalf("after this visit's read: inflight %d, status %q", m.workspace.pr.inflight, prBottom(m))
	}
}

func TestKeyClearsTransientStatusButErrorSurvivesUntilNextKey(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	m.prSay("approved acme/web#101")
	m.handleKey(runeKey("%"))
	if got := prBottom(m); got != "approved acme/web#101" {
		t.Fatalf("an unknown key left %q, want the status restored", got)
	}
	m.handleKey(runeKey("j"))
	if got := m.workspace.pr.list.Transient(); got != "" {
		t.Fatalf("a key left the status %q", got)
	}
	m.handleKey(runeKey("h"))
	m.handleKey(runeKey("%"))
	if got := m.workspace.pr.list.Transient(); got != "nothing hidden" {
		t.Fatalf("an unknown key after h left %q, want the list's own text restored", got)
	}
	m.prSay("error: approve: HTTP 422")
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	m.handleKey(runeKey("%"))
	if got := m.workspace.pr.list.Transient(); got != "error: approve: HTTP 422" {
		t.Fatalf("the error did not survive an update and an unknown key: %q", got)
	}
	m.handleKey(runeKey("k"))
	if got := m.workspace.pr.list.Transient(); got != "" {
		t.Fatalf("the next key left the error: %q", got)
	}
}

func TestPrTrackShowsBusyThenDoneOrError(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	var deadline time.Duration
	cmd := m.prTrack("approving acme/web#101...", "approved acme/web#101", func(ctx context.Context) error {
		d, ok := ctx.Deadline()
		if ok {
			deadline = time.Until(d)
		}
		return nil
	})
	if got := m.workspace.pr.list.Transient(); got != "approving acme/web#101..." {
		t.Fatalf("busy text %q", got)
	}
	m.handleMsg(cmd())
	if got := m.workspace.pr.list.Transient(); got != "approved acme/web#101" {
		t.Fatalf("done text %q", got)
	}
	if deadline <= time.Minute || deadline > 2*time.Minute {
		t.Fatalf("the run's deadline is %v away, want 2 minutes", deadline)
	}
	t.Run("an error says its first line without the argv", func(t *testing.T) {
		cmd := m.prTrack("approving acme/web#101...", "approved acme/web#101", func(context.Context) error {
			return fmt.Errorf("approve: %w", &exec.Error{Name: "gh", Args: []string{"api", "--secret-argv"}, Stderr: "HTTP 422: \x1b[31mnope\nmore", Err: errors.New("exit status 1")})
		})
		m.handleMsg(cmd())
		if got := m.workspace.pr.list.Transient(); got != "error: HTTP 422: [31mnope" && got != "error: HTTP 422: nope" {
			t.Fatalf("error text %q", got)
		}
	})
	t.Run("a plain error says its first line", func(t *testing.T) {
		cmd := m.prTrack("closing...", "closed", func(context.Context) error { return errors.New("boom\nstack") })
		m.handleMsg(cmd())
		if got := m.workspace.pr.list.Transient(); got != "error: boom" {
			t.Fatalf("error text %q", got)
		}
	})
	t.Run("only the latest action says done", func(t *testing.T) {
		a := m.prTrack("a...", "a done", func(context.Context) error { return nil })
		b := m.prTrack("b...", "b done", func(context.Context) error { return nil })
		m.handleMsg(a())
		if got := m.workspace.pr.list.Transient(); got != "b..." {
			t.Fatalf("an earlier action's done replaced the later busy text: %q", got)
		}
		m.handleMsg(b())
		if got := m.workspace.pr.list.Transient(); got != "b done" {
			t.Fatalf("done text %q", got)
		}
	})
}

func TestPRTrackErrorAfterLeavingIsSaidOnReEnter(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	ok := m.prTrack("merging...", "merge requested", func(context.Context) error { return nil })
	bad := m.prTrack("closing...", "closed", func(context.Context) error { return errors.New("not allowed") })
	m.handleKey(key("esc"))
	m.handleMsg(ok())
	m.handleMsg(bad())
	m.handleKey(prToggleKey(m))
	if got := m.workspace.pr.list.Transient(); got != "error: not allowed" {
		t.Fatalf("on re-enter the status is %q, want the late error", got)
	}
	m.handleKey(key("esc"))
	m.handleKey(prToggleKey(m))
	if got := m.workspace.pr.list.Transient(); got != "" {
		t.Fatalf("the late error was said twice: %q", got)
	}
	t.Run("a done of an earlier visit is not said", func(t *testing.T) {
		cmd := m.prTrack("merging...", "merge requested", func(context.Context) error { return nil })
		m.handleKey(key("esc"))
		m.handleKey(prToggleKey(m))
		m.handleMsg(cmd())
		if got := m.workspace.pr.list.Transient(); got != "" {
			t.Fatalf("a done of an earlier visit said %q", got)
		}
	})
}

func TestSessionScanAndPostWriteReadDoNotStartTheClock(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	if m.prHeadsCmd() == nil || m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatal("a session scan started the clock")
	}
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen})
	if m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatal("a session scan's answer touched the clock")
	}
	quiet := m.prFetchCmd(true, prQuiet)
	if quiet == nil || m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("a quiet read: cmd %t, inflight %d, %q", quiet != nil, m.workspace.pr.inflight, prBottom(m))
	}
	if n := prClocks(prRunAll(quiet)); n != 0 {
		t.Fatalf("a quiet read started %d clock chains", n)
	}
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	m.handleMsg(prMsgOf[prFetchMsg](t, quiet))
	if m.workspace.pr.inflight != 1 || prBottom(m) != "🕐" {
		t.Fatalf("a quiet answer stopped the update's clock: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if m.workspace.pr.inflight != 0 {
		t.Fatalf("inflight %d after both answers", m.workspace.pr.inflight)
	}
}

func TestStatusTextIsSanitised(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	m.prSay("linked to \x1b]8;;https://evil\x07evil\x1b]8;;\x07\nsecond\tline")
	got := m.workspace.pr.list.Transient()
	if strings.ContainsAny(got, "\x1b\x07\n\t") {
		t.Fatalf("status %q keeps control characters", got)
	}
	if !strings.HasPrefix(got, "linked to ") {
		t.Fatalf("status %q lost its text", got)
	}
}

const prTwoRepoConfig = prTestConfig + "[repos.\"acme/api\"]\npath = \"/tmp/acme-api\"\n"

const prThreeRepoConfig = prTwoRepoConfig + "[repos.\"acme/cli\"]\npath = \"/tmp/acme-cli\"\n"

// prReenter leaves, writes body and enters again, and returns the answer of
// the config load the entry started, read while the file held body.
func prReenter(t *testing.T, m *Model, body string) prConfigMsg {
	t.Helper()
	m.handleKey(key("esc"))
	prWriteConfigFile(t, body)
	_, enter := m.handleKey(prToggleKey(m))
	return prMsgOf[prConfigMsg](t, enter)
}

func TestPRAFailedReloadIsNotUndoneByTheEntrysOlderAnswer(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "")
	if !m.workspace.pr.cfgFailed {
		t.Fatal("test setup: the config did not fail")
	}
	older := prReenter(t, m, prTwoRepoConfig)
	prWriteConfigFile(t, "login = [\n")
	_, r := m.handleKey(runeKey("r"))
	if r == nil {
		t.Fatal("test setup: r started nothing")
	}
	m.handleMsg(prMsgOf[prConfigMsg](t, r))
	if _, cmd := m.handleMsg(older); cmd != nil {
		t.Fatal("the entry's older answer started work after r's answer")
	}
	if m.workspace.pr.poller != nil || len(m.workspace.pr.cfg.Repos) != 0 {
		t.Fatalf("the entry's older config was applied over r's: %+v", m.workspace.pr.cfg.Repos)
	}
	if text := prFrameText(m); !strings.Contains(text, "error: parse "+prConfigPath()) {
		t.Fatalf("r's error left the banner:\n%s", text)
	}
	if m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("the older answer touched the clock: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
}

func TestPRAReloadIsNotUndoneByTheEntrysOlderAnswer(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	older := prReenter(t, m, prTwoRepoConfig)
	prWriteConfigFile(t, prThreeRepoConfig)
	_, r := m.handleKey(runeKey("r"))
	if r == nil {
		t.Fatal("test setup: r started nothing")
	}
	_, read := m.handleMsg(prMsgOf[prConfigMsg](t, r))
	reloaded := m.workspace.pr.poller
	if len(m.workspace.pr.cfg.Repos) != 3 {
		t.Fatalf("test setup: r applied %d repos, want 3", len(m.workspace.pr.cfg.Repos))
	}
	if _, cmd := m.handleMsg(older); cmd != nil {
		t.Fatal("the entry's older answer started work after r's answer")
	}
	if m.workspace.pr.poller != reloaded || len(m.workspace.pr.cfg.Repos) != 3 || m.prOptions().RepoCount != 3 {
		t.Fatalf("the entry's older config replaced r's: %d repos", len(m.workspace.pr.cfg.Repos))
	}
	if m.workspace.pr.inflight != 1 || prBottom(m) != "🕐" {
		t.Fatalf("the older answer touched the clock: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
	m.handleMsg(prMsgOf[prFetchMsg](t, read))
	if m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("the clock did not stop when r's read ended: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
}

func TestPRAStaleReloadAnswerReleasesItsClockOnce(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	_, r := m.handleKey(runeKey("r"))
	stale := prMsgOf[prConfigMsg](t, r)
	newer := prMsgOf[prConfigMsg](t, m.prConfigCmd(false))
	_, tick := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	if m.workspace.pr.inflight != 2 {
		t.Fatalf("test setup: inflight %d, want r's and the update's", m.workspace.pr.inflight)
	}
	for range 2 {
		if _, cmd := m.handleMsg(stale); cmd != nil {
			t.Fatal("a stale reload answer started a read")
		}
	}
	if m.workspace.pr.inflight != 1 || prBottom(m) != "🕐" {
		t.Fatalf("a stale reload answer released %d counts, want exactly its own: %q", 2-m.workspace.pr.inflight, prBottom(m))
	}
	m.handleMsg(newer)
	m.handleMsg(prMsgOf[prFetchMsg](t, tick))
	if m.workspace.pr.inflight != 0 || strings.Contains(prBottom(m), "🕐") {
		t.Fatalf("the clock did not stop when the update ended: inflight %d, %q", m.workspace.pr.inflight, prBottom(m))
	}
}
