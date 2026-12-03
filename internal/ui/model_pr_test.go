package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prTestPR(n int, title string) domain.PR {
	p := dt.PR("acme/web", n, dt.Author("someone", "User"))
	p.Title = title
	return p
}

func prTestData() list.Data {
	return list.Data{
		Others: []classify.Item{
			{PR: prTestPR(101, "Fix the flaky login test"), State: classify.AwaitingHuman},
			{PR: prTestPR(102, "Add rate limiting"), State: classify.NewDirect},
			{PR: prTestPR(103, "Bump the toolchain"), State: classify.NewDirect},
		},
		Own: []classify.Item{{PR: prTestPR(201, "Tidy the footer"), State: classify.Approved}},
	}
}

// prModel is shotModel in the PR view, fed the test rows.
func prModel(t *testing.T) *Model {
	t.Helper()
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("the PR toggle key did not enter the PR view")
	}
	m.workspace.pr.list.SetData(prTestData())
	preparedView(m)
	return m
}

type realRail struct {
	selection uirail.Selection
	selected  bool
	collapsed []string
	sessions  []store.Session
	effects   int
	surfaces  int
	busy      bool
}

func realRailOf(m *Model) realRail {
	selection, ok := m.rail.Selected()
	effects := len(m.effects.Main.Pending) + len(m.effects.Input.Pending) + len(m.effects.Remote.Pending)
	for _, job := range []*uieffects.Job{m.effects.Main.Active, m.effects.Input.Active, m.effects.Remote.Active} {
		if job != nil {
			effects++
		}
	}
	return realRail{
		selection: selection, selected: ok, collapsed: slices.Clone(m.rail.Collapsed()),
		sessions: slices.Clone(m.workspace.sessions), effects: effects, surfaces: len(m.surfaces), busy: m.rail.Busy(),
	}
}

func prSelected(t *testing.T, m *Model) int {
	t.Helper()
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		t.Fatal("the PR list has no selection")
	}
	return item.PR.Number
}

// prRowY is the frame row that paints text in the left column.
func prRowY(t *testing.T, m *Model, text string) int {
	t.Helper()
	rows := strings.Split(ansi.Strip(preparedView(m)), "\n")
	y0, y1 := m.bodyYRange()
	for y := y0; y < y1 && y < len(rows); y++ {
		if strings.Contains(rows[y], text) {
			return y
		}
	}
	t.Fatalf("the frame painted no %q in its body", text)
	return 0
}

func TestPRViewEnterAndLeaveLeaveTheRealRailUntouched(t *testing.T) {
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	before := realRailOf(m)
	frame := m.layout.displayedRail
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("the PR toggle key did not enter the PR view")
	}
	preparedView(m)
	if reflect.DeepEqual(m.layout.displayedRail.Lines, frame.Lines) {
		t.Fatal("the PR view painted the real rail's frame")
	}
	m.handleKey(key("esc"))
	if m.workspace.pr.on {
		t.Fatal("esc did not leave the PR view")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatalf("the real rail changed across the PR view:\nbefore %+v\nafter  %+v", before, after)
	}
	if !reflect.DeepEqual(m.layout.displayedRail.Lines, frame.Lines) {
		t.Fatal("leaving did not restore the real rail's frame")
	}
	if railSelectedSession(m).Name != "notes" {
		t.Fatalf("selected %q after leaving, want notes", railSelectedSession(m).Name)
	}
	m.handleKey(prToggleKey(m))
	m.handleKey(prToggleKey(m))
	if m.workspace.pr.on {
		t.Fatal("the PR toggle key did not toggle the PR view off")
	}
}

func TestPRViewRefusedWhileRailBusy(t *testing.T) {
	t.Run("search", func(t *testing.T) {
		m := shotModel()
		preparedView(m)
		m.handleKey(runeKey("/"))
		if !m.rail.Busy() {
			t.Fatal("test setup: / did not start the search")
		}
		m.handleKey(prToggleKey(m))
		if m.workspace.pr.on {
			t.Fatal("the toggle key typed into the search toggled the PR view")
		}
	})
	t.Run("row menu", func(t *testing.T) {
		m := shotModel()
		preparedView(m)
		y0, _ := m.bodyYRange()
		m.handleMouse(tea.MouseMsg{X: 2, Y: y0, Action: tea.MouseActionPress, Button: tea.MouseButtonRight})
		if !m.rail.MenuOpen() || !m.rail.Busy() {
			t.Fatal("test setup: the right click opened no row menu")
		}
		m.handleKey(prToggleKey(m))
		if m.workspace.pr.on {
			t.Fatal("the toggle key entered the PR view over the row menu")
		}
	})
}

func TestPRViewRefusedWithSurfaceOpen(t *testing.T) {
	for name, open := range map[string]func(m *Model){
		"help":   func(m *Model) { m.openHelp() },
		"resize": func(m *Model) { m.enterResizeMode() },
	} {
		t.Run(name, func(t *testing.T) {
			m := shotModel()
			preparedView(m)
			open(m)
			if len(m.surfaces) == 0 {
				t.Fatal("test setup: nothing opened")
			}
			if m.prCanEnter() {
				t.Fatal("the PR view may open under a surface")
			}
			m.handleKey(prToggleKey(m))
			if m.workspace.pr.on {
				t.Fatal("the toggle key entered the PR view under a surface")
			}
		})
	}
}

func TestPRViewRefusedWhileFocusedOrQuitting(t *testing.T) {
	m := shotModel()
	m.push(newFocusSurface(m))
	if m.prCanEnter() {
		t.Fatal("the PR view may open over a focused session")
	}
	for name, set := range map[string]func(m *Model){
		"quitting": func(m *Model) { m.effects.Quitting = true },
		"booting":  func(m *Model) { m.startup.Booting = true },
	} {
		t.Run(name, func(t *testing.T) {
			m := shotModel()
			set(m)
			m.handleKey(prToggleKey(m))
			if m.workspace.pr.on {
				t.Fatalf("the toggle key entered the PR view while %s", name)
			}
		})
	}
}

func TestPRViewOpenReviewAndRefreshWithoutASessionStartNothing(t *testing.T) {
	for _, msg := range []tea.KeyMsg{key("enter"), {Type: tea.KeyRight}, runeKey("A"), runeKey("r"), {Type: tea.KeyCtrlR}} {
		m := prModel(t)
		before := realRailOf(m)
		if _, cmd := m.handleKey(msg); cmd != nil || !m.prActive() {
			t.Fatalf("%s: cmd %v, active %t", msg, cmd != nil, m.prActive())
		}
		if after := realRailOf(m); !reflect.DeepEqual(after, before) {
			t.Fatalf("%s reached the real rail", msg)
		}
	}
}

func TestPRViewKeysFenceTheForeground(t *testing.T) {
	m := prModel(t)
	for _, msg := range []tea.KeyMsg{runeKey("j"), runeKey("x")} {
		before := m.gens.foreground
		m.handleKey(msg)
		if m.gens.foreground <= before {
			t.Errorf("%s did not take the foreground", msg)
		}
	}
}

func TestPRViewHelpSettingsMessagesQuitStillWork(t *testing.T) {
	m := prModel(t)
	m.services.cfg = config.Config{Tools: map[string]config.Tool{"claude": {Command: "cat"}}}
	m.handleKey(runeKey("?"))
	if _, ok := surfaceOf[*prHelpSurface](m); !ok {
		t.Fatal("? opened no PR key map")
	}
	m.Pop()
	m.handleKey(runeKey("M"))
	if !m.noticesOpen() {
		t.Fatal("M opened no messages")
	}
	m.Pop()
	m.handleKey(runeKey("s"))
	if !m.settingsOpen() {
		t.Fatal("s opened no settings")
	}
	m.Pop()
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
	if !m.layout.split.ResizeMode {
		t.Fatal("the resize key did not arm the divider")
	}
	m.exitResizeMode(false)
	if !m.prActive() {
		t.Fatal("the root keys left the PR view")
	}
	m.handleKey(runeKey("q"))
	if !m.effects.Quitting {
		t.Fatal("q did not quit")
	}
}

func TestPRViewWheelMovesTheListNotTheRail(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y0, _ := m.bodyYRange()
	start := prSelected(t, m)
	m = wheel(m, tea.MouseButtonWheelDown, 3, y0+3)
	if prSelected(t, m) == start {
		t.Fatal("the wheel over the list did not move it")
	}
	moved := prSelected(t, m)
	m = wheel(m, tea.MouseButtonWheelDown, m.dividerX()+10, y0+3)
	if prSelected(t, m) == moved {
		t.Fatal("the wheel over the detail did not move the list")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("the wheel moved the real rail")
	}
}

func TestPRViewLeftColumnClickSelectsAListRow(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y := prRowY(t, m, "#103")
	m = leftClick(m, 4, y)
	if got := prSelected(t, m); got != 103 {
		t.Fatalf("selected #%d, want #103", got)
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("the click reached the real rail")
	}
}

func TestPRViewContentColumnPressDoesNotFocusARealSession(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y0, _ := m.bodyYRange()
	m = leftClick(m, m.dividerX()+10, y0+2)
	if m.focused() || !m.prActive() {
		t.Fatal("a press on the detail focused the real selection")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("a press on the detail reached the real rail")
	}
}

func TestPRViewRightClickIsSwallowed(t *testing.T) {
	m := shotModel()
	preparedView(m)
	y0, _ := m.bodyYRange()
	// A left press on a rail row arms the rail's click focus, which any
	// press that reaches rail.Mouse clears: the spy on the real rail.
	m = leftPress(m, 10, y0+1)
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("the PR toggle key did not enter the PR view")
	}
	m.workspace.pr.list.SetData(prTestData())
	preparedView(m)
	rail := m.rail
	start := prSelected(t, m)
	y := prRowY(t, m, "#103")
	divider := m.dividerX()
	for _, x := range []int{4, divider + 1, divider + 10} {
		for _, button := range []tea.MouseButton{tea.MouseButtonRight, tea.MouseButtonMiddle} {
			for _, action := range []tea.MouseAction{tea.MouseActionPress, tea.MouseActionRelease} {
				if _, _, ok := m.prMouse(tea.MouseMsg{X: x, Y: y, Action: action, Button: button}); !ok {
					t.Errorf("x %d button %v action %v fell through to the real rail", x, button, action)
				}
				m.handleMouse(tea.MouseMsg{X: x, Y: y, Action: action, Button: button})
			}
		}
	}
	if _, _, ok := m.prMouse(tea.MouseMsg{X: divider, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}); ok {
		t.Error("a left press on the divider did not fall through to the drag")
	}
	if !reflect.DeepEqual(m.rail, rail) {
		t.Fatal("a right or middle click reached the real rail")
	}
	if m.rail.MenuOpen() || prSelected(t, m) != start {
		t.Fatalf("a right or middle click acted: menu %t, selected #%d", m.rail.MenuOpen(), prSelected(t, m))
	}
}

func TestPRViewDividerDragStillWorks(t *testing.T) {
	m := prModel(t)
	y0, _ := m.bodyYRange()
	ratio, x := m.layout.split.Ratio, m.dividerX()
	m.handleMouse(tea.MouseMsg{X: x, Y: y0 + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.layout.split.Dragging {
		t.Fatal("a press on the divider started no drag")
	}
	m.handleMouse(tea.MouseMsg{X: x + 12, Y: y0 + 1, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft})
	m.handleMouse(tea.MouseMsg{X: x + 12, Y: y0 + 1, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if m.layout.split.Dragging || m.layout.split.Ratio == ratio {
		t.Fatalf("the drag did not move the divider: dragging %t ratio %v", m.layout.split.Dragging, m.layout.split.Ratio)
	}
	if !m.prActive() || !strings.Contains(ansi.Strip(preparedView(m)), "#101") {
		t.Fatal("the drag left the PR view")
	}
}

type prStubReader struct {
	mu               sync.Mutex
	res              github.Result
	err              error
	fetches, updates int
}

func (r *prStubReader) read(count *int) (github.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*count++
	return r.res, r.err
}

func (r *prStubReader) Fetch(context.Context, string) (github.Result, error) {
	return r.read(&r.fetches)
}
func (r *prStubReader) Update(context.Context, string) (github.Result, error) {
	return r.read(&r.updates)
}
func (r *prStubReader) Spent(time.Duration) int { return 0 }

func (r *prStubReader) OpenInBrowser(context.Context, string, int) error { return nil }

func (r *prStubReader) Checks(context.Context, string, string) (github.CheckSet, error) {
	return github.CheckSet{}, nil
}

func (r *prStubReader) FetchPRs(context.Context, []github.Ref) ([]domain.PR, []string, error) {
	return nil, nil, nil
}

func (r *prStubReader) counts() (fetches, updates int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fetches, r.updates
}

func prWriteConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

const prTestConfig = "login = \"me-login\"\n[repos.\"acme/web\"]\npath = \"/tmp/acme-web\"\n"

// prWire points the PR view at a config file and a poller over rd and run;
// the poll tick and the clock tick answer at once.
func prWire(t *testing.T, path string, rd github.Reader, run exec.Runner) {
	t.Helper()
	oldPath, oldNew, oldTick, oldClock := prConfigPath, prNewPoller, prTick, prClockTick
	now := func(_ time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		return func() tea.Msg { return fn(time.Time{}) }
	}
	prTick, prClockTick = now, now
	prConfigPath = func() string { return path }
	prNewPoller = func(cfg prconfig.Config, _ func(domain.PR) classify.Mark) *refresh.Poller {
		return refresh.NewPoller(rd, run, cfg)
	}
	t.Cleanup(func() { prConfigPath, prNewPoller, prTick, prClockTick = oldPath, oldNew, oldTick, oldClock })
}

// prMsgOf runs cmd and every command a batch holds, and returns the first
// message of type T; the tick that a batch also holds never answers in time.
func prMsgOf[T tea.Msg](t *testing.T, cmd tea.Cmd) T {
	t.Helper()
	out := make(chan tea.Msg, 8)
	var run func(c tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					run(sub)
				}
				return
			}
			out <- msg
		}()
	}
	run(cmd)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case msg := <-out:
			if v, ok := msg.(T); ok {
				return v
			}
		case <-deadline:
			var zero T
			t.Fatalf("no %T from the command", zero)
		}
	}
}

// prLive enters the PR view and delivers the config and the first fetch.
func prLive(t *testing.T, rd github.Reader, run exec.Runner, body string) *Model {
	t.Helper()
	prWire(t, prWriteConfig(t, body), rd, run)
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	_, cmd := m.handleKey(prToggleKey(m))
	if cmd == nil {
		t.Fatal("the toggle key returned no command to load the config")
	}
	cfg := prMsgOf[prConfigMsg](t, cmd)
	_, cmd = m.handleMsg(cfg)
	if cmd != nil {
		_, _ = m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	}
	return m
}

// prRunAll runs cmd and every command a batch holds, in order, and returns
// the messages; the wired tick answers at once, so a chain shows as a prTickMsg.
func prRunAll(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, sub := range batch {
			out = append(out, prRunAll(sub)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func prTicks(msgs []tea.Msg) (n int) {
	for _, msg := range msgs {
		if _, ok := msg.(prTickMsg); ok {
			n++
		}
	}
	return n
}

func prFrameText(m *Model) string {
	var rows []string
	for _, l := range m.workspace.pr.list.Lines(300, 30) {
		rows = append(rows, ansi.Strip(l.Text))
	}
	return strings.Join(rows, "\n")
}

func prStubResult() github.Result {
	return github.Result{PRs: []domain.PR{prTestPR(101, "Fix the flaky login test"), prTestPR(102, "Add rate limiting")}}
}

func TestPRFetchResultFillsTheList(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	text := prFrameText(m)
	for _, want := range []string{"Fix the flaky login test", "Add rate limiting"} {
		if !strings.Contains(text, want) {
			t.Errorf("the list does not show %q:\n%s", want, text)
		}
	}
	if opts := m.prOptions(); opts.RepoCount != 1 {
		t.Errorf("RepoCount %d, want the one configured repo", opts.RepoCount)
	}
}

func TestPRFetchStaleGenerationDropped(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	old := m.workspace.pr.gen
	m.handleKey(key("esc"))
	_, cmd := m.handleKey(prToggleKey(m))
	m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	if m.workspace.pr.gen == old {
		t.Fatal("entering again kept the generation")
	}
	before := prFrameText(m)
	other := prTestPR(999, "From a stale fetch")
	res := refresh.Result{Others: []classify.Item{{PR: other, State: classify.NewDirect}}}
	for name, msg := range map[string]tea.Msg{
		"fetch":  prFetchMsg{gen: old, res: res},
		"tick":   prTickMsg{gen: old},
		"config": prConfigMsg{gen: old, err: errors.New("stale")},
	} {
		if _, cmd := m.handleMsg(msg); cmd != nil {
			t.Errorf("a stale %s started more work", name)
		}
	}
	if after := prFrameText(m); after != before || strings.Contains(after, "stale fetch") {
		t.Fatalf("a stale result changed the list:\n%s", after)
	}
}

func TestPRFetchResultAfterLeavingIsDropped(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	gen := m.workspace.pr.gen
	m.handleKey(key("esc"))
	m.handleMsg(prFetchMsg{gen: gen})
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, err: errors.New("late")})
	if strings.Contains(prFrameText(m), "late") {
		t.Fatal("a result after leaving reached the list")
	}
}

func TestPRFetchErrorKeepsRowsAndShowsBanner(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	rd.mu.Lock()
	rd.err = errors.New("GitHub exploded\nsecond line")
	rd.mu.Unlock()
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	_, _ = m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	text := prFrameText(m)
	for _, want := range []string{"error: acme/web: GitHub exploded", "stale:", "Fix the flaky login test"} {
		if !strings.Contains(text, want) {
			t.Errorf("the list lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "second line") {
		t.Errorf("the banner shows more than the first line:\n%s", text)
	}
}

func TestPRFetchErrorWithoutRowsIsNotStale(t *testing.T) {
	rd := &prStubReader{err: errors.New("down")}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	if text := prFrameText(m); !strings.Contains(text, "error: acme/web: down") || strings.Contains(text, "stale:") {
		t.Fatalf("an error with no rows:\n%s", text)
	}
}

func TestPRFetchWarningsPassThrough(t *testing.T) {
	res := prStubResult()
	res.Warnings = []string{"acme/web#101: review threads truncated"}
	m := prLive(t, &prStubReader{res: res}, &exec.Fake{}, prTestConfig)
	if text := prFrameText(m); !strings.Contains(text, "warning: acme/web#101: review threads truncated") {
		t.Fatalf("no warning banner:\n%s", text)
	}
}

func TestPRFetchNotLoggedInShowsTheReason(t *testing.T) {
	fake := &exec.Fake{Handler: func(string, []string) ([]byte, error) {
		return nil, exec.Failure("To get started with GitHub CLI, please run:  gh auth login")
	}}
	m := prLive(t, github.NewReader(fake), fake, prTestConfig)
	if text := prFrameText(m); !strings.Contains(text, "gh is not authenticated, run `gh auth login`") {
		t.Fatalf("the reason is not shown:\n%s", text)
	}
}

func TestPRNoReposShowsConfigPath(t *testing.T) {
	t.Run("no repos", func(t *testing.T) {
		m := prLive(t, &prStubReader{}, &exec.Fake{}, "login = \"me-login\"\n")
		want := `no PR repos configured: add [repos."owner/name"] with a path to ` + prConfigPath()
		if text := prFrameText(m); !strings.Contains(text, want) {
			t.Fatalf("want %q in\n%s", want, text)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		m := prLive(t, &prStubReader{}, &exec.Fake{}, "")
		if text := prFrameText(m); !strings.Contains(text, "with a path to "+prConfigPath()) {
			t.Fatalf("the missing file's path is not named:\n%s", text)
		}
	})
	t.Run("malformed", func(t *testing.T) {
		m := prLive(t, &prStubReader{}, &exec.Fake{}, "login = [\n")
		if text := prFrameText(m); !strings.Contains(text, "error: parse "+prConfigPath()) {
			t.Fatalf("a parse error is not shown as itself:\n%s", text)
		}
	})
}

func TestPRTickRearmsOnlyWhileOn(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	gen := m.workspace.pr.gen
	_, cmd := m.handleMsg(prTickMsg{gen: gen})
	if n := prTicks(prRunAll(cmd)); n != 1 {
		t.Fatalf("a tick while on started %d chains, want 1", n)
	}
	m.handleKey(key("esc"))
	if _, cmd := m.handleMsg(prTickMsg{gen: gen}); prTicks(prRunAll(cmd)) != 0 {
		t.Fatal("a tick after leaving re-armed")
	}
	if _, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen}); prTicks(prRunAll(cmd)) != 0 {
		t.Fatal("a tick of the current generation re-armed while off")
	}
}

func prFetches(msgs []tea.Msg) (n int) {
	for _, msg := range msgs {
		if _, ok := msg.(prFetchMsg); ok {
			n++
		}
	}
	return n
}

func TestPRTickUnderAFocusedSessionKeepsTheChainButDoesNotFetch(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	m.push(newFocusSurface(m))
	if m.prActive() {
		t.Fatal("test setup: the PR view is still active over the focused session")
	}
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	msgs := prRunAll(cmd)
	if prTicks(msgs) != 1 || prFetches(msgs) != 0 {
		t.Fatalf("a hidden tick: %d ticks, %d fetches; want 1 and 0", prTicks(msgs), prFetches(msgs))
	}
	m.Pop()
	_, cmd = m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	msgs = prRunAll(cmd)
	if prTicks(msgs) != 1 || prFetches(msgs) != 1 {
		t.Fatalf("a tick back in the view: %d ticks, %d fetches; want 1 and 1", prTicks(msgs), prFetches(msgs))
	}
}

func TestPRTwoConfigAnswersOfOneGenerationStartOneChain(t *testing.T) {
	prWire(t, prWriteConfig(t, prTestConfig), &prStubReader{res: prStubResult()}, &exec.Fake{})
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	_, cmd := m.handleKey(prToggleKey(m))
	msg := prMsgOf[prConfigMsg](t, cmd)
	var ticks int
	for range 2 {
		_, cmd := m.handleMsg(msg)
		ticks += prTicks(prRunAll(cmd))
	}
	if ticks != 1 {
		t.Fatalf("two config answers of one generation started %d tick chains, want 1", ticks)
	}
}

func TestPRRefreshBeforeTheConfigAnswersStartsOneChain(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "")
	if !m.workspace.pr.cfgFailed {
		t.Fatal("test setup: the config did not fail")
	}
	m.handleKey(key("esc"))
	_, enter := m.handleKey(prToggleKey(m))
	if err := os.WriteFile(prConfigPath(), []byte(prTestConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, retry := m.handleKey(runeKey("r"))
	if retry == nil {
		t.Fatal("r returned no command while the config was failed")
	}
	var ticks int
	for _, cmd := range []tea.Cmd{enter, retry} {
		_, next := m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
		ticks += prTicks(prRunAll(next))
	}
	if ticks != 1 {
		t.Fatalf("%d tick chains are live, want 1", ticks)
	}
}

func TestPRDoubleRefreshOnAFailedConfigStartsOneChain(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "")
	if err := os.WriteFile(prConfigPath(), []byte(prTestConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, first := m.handleKey(runeKey("r"))
	if _, second := m.handleKey(runeKey("r")); second != nil {
		t.Fatal("a second r while the first retry runs started more work")
	}
	_, next := m.handleMsg(prMsgOf[prConfigMsg](t, first))
	if ticks := prTicks(prRunAll(next)); ticks != 1 {
		t.Fatalf("%d tick chains are live, want 1", ticks)
	}
}

func TestPRConfigRetryOfAnEarlierVisitIsDropped(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "")
	if !m.workspace.pr.cfgFailed {
		t.Fatal("test setup: the config did not fail")
	}
	write := func(body string) {
		if err := os.WriteFile(prConfigPath(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(prTestConfig)
	_, a := m.handleKey(runeKey("r"))
	first := prMsgOf[prConfigMsg](t, a)
	m.handleKey(key("esc"))
	write(prTestConfig + "[repos.\"acme/api\"]\npath = \"/tmp/acme-api\"\n")
	_, b := m.handleKey(prToggleKey(m))
	second := prMsgOf[prConfigMsg](t, b)
	m.handleMsg(first)
	if m.workspace.pr.poller != nil {
		t.Fatal("the answer of a retry from the last visit was applied")
	}
	m.handleMsg(second)
	if m.workspace.pr.poller == nil || len(m.workspace.pr.cfg.Repos) != 2 {
		t.Fatalf("this visit's config was not applied: %+v", m.workspace.pr.cfg.Repos)
	}
}

func TestPRPollIntervalComesFromTheConfig(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "refresh_minutes = 7\n"+prTestConfig)
	if got := m.workspace.pr.poller.Interval(); got != 7*time.Minute {
		t.Fatalf("interval %v, want 7m", got)
	}
}

func TestPRFetchRunsInACmdNotOnUpdate(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	fake := &exec.Fake{Handler: func(string, []string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return nil, errors.New("offline")
	}}
	path := prWriteConfig(t, "")
	prWire(t, path, github.NewReader(fake), fake)
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	_, cmd := m.handleKey(prToggleKey(m))
	if cmd == nil {
		t.Fatal("the toggle key returned no command")
	}
	if err := os.WriteFile(path, []byte(prTestConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := calls
	mu.Unlock()
	if before != 0 {
		t.Fatalf("%d gh calls ran on the update path", before)
	}
	msg := prMsgOf[prConfigMsg](t, cmd)
	if msg.err != nil || len(msg.cfg.Repos) != 1 {
		t.Fatalf("the command did not read the config written after the toggle key: %+v", msg)
	}
	_, cmd = m.handleMsg(msg)
	mu.Lock()
	before = calls
	mu.Unlock()
	if cmd == nil || before != 0 {
		t.Fatalf("the config message ran %d gh calls itself, cmd %t", before, cmd != nil)
	}
	prMsgOf[prFetchMsg](t, cmd)
	mu.Lock()
	defer mu.Unlock()
	if calls == 0 {
		t.Fatal("the fetch command made no gh call")
	}
}

func TestPRRefreshKeyForcesAFullRead(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	if f, u := rd.counts(); f != 1 || u != 0 {
		t.Fatalf("after entering: %d fetches, %d updates, want 1 and 0", f, u)
	}
	_, cmd := m.handleMsg(prTickMsg{gen: m.workspace.pr.gen})
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if f, u := rd.counts(); f != 1 || u != 1 {
		t.Fatalf("after a tick: %d fetches, %d updates, want 1 and 1", f, u)
	}
	_, cmd = m.handleKey(runeKey("r"))
	if cmd == nil {
		t.Fatal("r returned no command")
	}
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if f, u := rd.counts(); f != 2 || u != 1 {
		t.Fatalf("after r: %d fetches, %d updates, want 2 and 1", f, u)
	}
}

func TestPRRefreshKeyRetriesAFailedConfig(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, "")
	if err := os.WriteFile(prConfigPath(), []byte(prTestConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd := m.handleKey(runeKey("r"))
	if cmd == nil {
		t.Fatal("r returned no command after a failed config")
	}
	cfg := prMsgOf[prConfigMsg](t, cmd)
	_, cmd = m.handleMsg(cfg)
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if text := prFrameText(m); !strings.Contains(text, "Add rate limiting") {
		t.Fatalf("the retry did not load the rows:\n%s", text)
	}
}

func TestPRConfigEditRebuildsThePoller(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	first := m.workspace.pr.poller
	m.handleKey(key("esc"))
	_, cmd := m.handleKey(prToggleKey(m))
	m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	if m.workspace.pr.poller != first {
		t.Fatal("an unchanged config rebuilt the poller")
	}
	m.handleKey(key("esc"))
	if err := os.WriteFile(prConfigPath(), []byte(prTestConfig+"[repos.\"acme/api\"]\npath = \"/tmp/acme-api\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd = m.handleKey(prToggleKey(m))
	m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	if m.workspace.pr.poller == first || m.prOptions().RepoCount != 2 {
		t.Fatalf("an edited config kept the poller, repo count %d", m.prOptions().RepoCount)
	}
}

func TestRoutePRMsgHandlesOnlyThePRMessages(t *testing.T) {
	m := prModel(t)
	for _, msg := range []tea.Msg{prFetchMsg{}, prTickMsg{}, prConfigMsg{}, prHeadsMsg{}, prDiffMsg{}, prClockMsg{}, prTrackedMsg{}} {
		if _, _, ok := m.routePRMsg(msg); !ok {
			t.Errorf("%T not handled", msg)
		}
	}
	for _, msg := range []tea.Msg{nil, tea.KeyMsg{}, struct{}{}} {
		if _, _, ok := m.routePRMsg(msg); ok {
			t.Errorf("%T handled", msg)
		}
	}
}
