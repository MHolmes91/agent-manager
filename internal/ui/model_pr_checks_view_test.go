package ui

import (
	"errors"
	"fmt"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
)

const prChecksHead = prWriteHead

// chNow is the pinned clock the fixtures are built against; prPinClock pins prNow to it.
var chNow = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func chJobID(run int64, name string) int64 {
	n := int64(0)
	for _, b := range []byte(name) {
		n = n*31 + int64(b)
	}
	return run*1_000_000 + n%1_000_000 + 1
}

// chCR is a check run that started ago before the pinned clock and ran for took.
func chCR(name, status, conclusion string, run int64, ago, took time.Duration) domain.CheckDetail {
	c := domain.CheckDetail{
		Check: domain.Check{Name: name, Kind: domain.CheckRun, Conclusion: conclusion, RunID: run}, Status: status, JobID: chJobID(run, name),
	}
	if run > 0 {
		c.URL = fmt.Sprintf("https://github.com/acme/web/actions/runs/%d/job/%d", run, c.JobID)
		c.RunURL = fmt.Sprintf("https://github.com/acme/web/actions/runs/%d", run)
		c.Workflow = fmt.Sprintf("Workflow %d", run)
	}
	if ago > 0 {
		c.StartedAt = chNow.Add(-ago)
	}
	if status == "COMPLETED" && ago > 0 {
		c.CompletedAt = c.StartedAt.Add(took)
	}
	return c
}

func chSC(name, state string) domain.CheckDetail {
	return domain.CheckDetail{Check: domain.Check{Name: name, Kind: domain.StatusContext, Conclusion: state}, CreatedAt: chNow.Add(-time.Hour)}
}

// chMixed has every group: three failed (one without a run, one status
// context), two running, two passed, one skipped and one cancelled.
func chMixed() github.CheckSet {
	return github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("lint", "COMPLETED", "FAILURE", 101, 10*time.Minute, 72*time.Second),
		chCR("build", "COMPLETED", "SUCCESS", 101, 10*time.Minute, 45*time.Second),
		chCR("Wiz IaC", "COMPLETED", "FAILURE", 0, 9*time.Minute, 5*time.Second),
		chSC("ci/legacy", "ERROR"),
		chCR("e2e", "IN_PROGRESS", "", 102, 3*time.Minute, 0),
		chCR("deploy preview", "QUEUED", "", 103, 0, 0),
		chCR("unit", "COMPLETED", "SUCCESS", 104, 8*time.Minute, 125*time.Second),
		chCR("docs", "COMPLETED", "SKIPPED", 105, 0, 0),
		chCR("release", "COMPLETED", "CANCELLED", 106, 7*time.Minute, 30*time.Second),
	}}
}

func chDone() github.CheckSet {
	return github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("lint", "COMPLETED", "SUCCESS", 101, 10*time.Minute, 72*time.Second),
		chCR("e2e", "COMPLETED", "FAILURE", 102, 3*time.Minute, 90*time.Second),
	}}
}

func chRunning() github.CheckSet {
	return github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("lint", "COMPLETED", "SUCCESS", 101, 10*time.Minute, 72*time.Second),
		chCR("e2e", "IN_PROGRESS", "", 102, 3*time.Minute, 0),
	}}
}

func chMany(n int) github.CheckSet {
	set := github.CheckSet{Head: prChecksHead}
	for i := range n {
		set.Checks = append(set.Checks, chCR(fmt.Sprintf("check-%02d", i), "COMPLETED", "SUCCESS", int64(200+i), time.Minute, time.Second))
	}
	return set
}

type chAnswer struct {
	set github.CheckSet
	err error
}

func chOK(set github.CheckSet) chAnswer { return chAnswer{set: set} }

// chHeld is a tick the rig has not fired: the checks popup and its writes
// wait on timers, which the tests fire by hand.
type chHeld struct {
	d   time.Duration
	msg tea.Msg
}

// chRig is the PR view over a poller whose reader answers checks reads from
// a script (the last answer repeats), with every tick held and every runner
// call scripted.
type chRig struct {
	*prWriteRig
	mu      sync.Mutex
	answers []chAnswer
	asked   int
	held    []chHeld
}

func newChRig(t *testing.T, answers ...chAnswer) *chRig {
	t.Helper()
	prPinClock(t)
	rig := &chRig{prWriteRig: newPrWriteRig(t, prNoQueue, nil), answers: answers}
	oldArgv := prWriteArgv
	prWriteArgv = append(slices.Clone(oldArgv), "open https://", "xdg-open https://")
	t.Cleanup(func() { prWriteArgv = oldArgv })
	prTick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		return func() tea.Msg { return chHeld{d: d, msg: fn(time.Time{})} }
	}
	rig.rd.checks = func(string, string) (github.CheckSet, error) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		rig.asked++
		if len(rig.answers) == 0 {
			return github.CheckSet{}, errors.New("no checks scripted")
		}
		a := rig.answers[0]
		if len(rig.answers) > 1 {
			rig.answers = rig.answers[1:]
		}
		return a.set, a.err
	}
	rig.m.prefs.glyphMode = presentation.GlyphModeBasic
	return rig
}

func (r *chRig) reads() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked
}

// run hands the messages cmd yields to the model, and those of the commands
// they return; a tick is held, not fired.
func (r *chRig) run(cmd tea.Cmd) {
	r.t.Helper()
	for _, msg := range prRunAll(cmd) {
		switch msg := msg.(type) {
		case nil:
		case chHeld:
			r.held = append(r.held, msg)
		default:
			_, next := r.m.handleMsg(msg)
			r.run(next)
		}
	}
}

func (r *chRig) heldOf(kind string) []chHeld {
	var out []chHeld
	for _, h := range r.held {
		if fmt.Sprintf("%T", h.msg) == kind {
			out = append(out, h)
		}
	}
	return out
}

func (r *chRig) polls() []time.Duration {
	var out []time.Duration
	for _, h := range r.heldOf("ui.prChecksPollMsg") {
		out = append(out, h.d)
	}
	return out
}

// fire runs the oldest held tick of kind and returns what it was.
func (r *chRig) fire(kind string) chHeld {
	r.t.Helper()
	for i, h := range r.held {
		if fmt.Sprintf("%T", h.msg) == kind {
			r.held = slices.Delete(r.held, i, i+1)
			_, cmd := r.m.handleMsg(h.msg)
			r.run(cmd)
			return h
		}
	}
	r.t.Fatalf("no held %s; held %v", kind, r.held)
	return chHeld{}
}

func (r *chRig) send(msg tea.KeyMsg) tea.Cmd {
	r.t.Helper()
	_, cmd := r.m.handleKey(msg)
	return cmd
}

// key presses each named key and runs what it returns.
func (r *chRig) key(names ...string) {
	r.t.Helper()
	for _, n := range names {
		r.run(r.send(chKey(n)))
	}
}

func chKey(name string) tea.KeyMsg {
	switch name {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEscape}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "ctrl+d":
		return tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+u":
		return tea.KeyMsg{Type: tea.KeyCtrlU}
	}
	return runeKey(name)
}

// open presses c on #101 and lands the first read.
func (r *chRig) open() *prChecksSurface {
	r.t.Helper()
	prGoTo(r.t, r.m, "1", 101)
	r.key("c")
	return r.popup()
}

func (r *chRig) popup() *prChecksSurface {
	r.t.Helper()
	s, ok := surfaceOf[*prChecksSurface](r.m)
	if !ok {
		r.t.Fatalf("no checks popup; stack %d, status %q", len(r.m.surfaces), prStatus(r.m))
	}
	return s
}

func (r *chRig) popupOpen() bool {
	_, ok := surfaceOf[*prChecksSurface](r.m)
	return ok
}

func (r *chRig) selected() string {
	r.t.Helper()
	s := r.popup()
	rows := s.rows()
	if s.cursor < 0 || s.cursor >= len(rows) {
		return ""
	}
	return rows[s.cursor].Name
}

func (r *chRig) say() string { return r.m.workspace.pr.list.Transient() }

func (r *chRig) moveTo(name string) {
	r.t.Helper()
	r.key("g", "g")
	for range len(r.popup().rows()) {
		if r.selected() == name {
			return
		}
		r.key("j")
	}
	r.t.Fatalf("no row %q in the popup:\n%s", name, strings.Join(chLines(r.m), "\n"))
}

func (r *chRig) calls() []string { return r.argv() }

// chFrame is the painted frame without styling.
func chFrame(m *Model) string { return ansi.Strip(preparedView(m)) }

// chLines is the popup's inner text, one string per card row.
func chLines(m *Model) []string {
	var out []string
	for _, l := range strings.Split(chFrame(m), "\n") {
		i, j := strings.Index(l, "│"), strings.LastIndex(l, "│")
		if i >= 0 && j > i {
			if t := strings.TrimSpace(l[i+len("│") : j]); t != "" || len(out) > 0 {
				out = append(out, t)
			}
		}
	}
	return out
}

func chText(m *Model) string { return strings.Join(chLines(m), "\n") }

func chFlat(s string) string {
	return strings.Join(strings.Fields(strings.TrimPrefix(strings.TrimSpace(s), ">")), " ")
}

// chRows are the check rows of the popup, flattened, with the section titles.
func chRows(m *Model) []string {
	var out []string
	in := false
	for _, l := range chLines(m) {
		switch {
		case strings.HasPrefix(l, "failed ("):
			in = true
		case strings.HasPrefix(l, "x close") || strings.HasPrefix(l, "x  close"):
			in = false
		}
		if in && l != "" {
			out = append(out, chFlat(l))
		}
	}
	return out
}

func prOpenChecksForMouse(t *testing.T, m *Model) {
	m.handleKey(prToggleKey(m))
	m.workspace.pr.list.SetData(prTestData())
	m.handleKey(runeKey("c"))
}

func TestPopupSurfaceAnswersTheMouse(t *testing.T) {
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	prOpenChecksForMouse(t, m)
	if _, ok := surfaceOf[*prChecksSurface](m); !ok {
		t.Fatalf("c opened no popup; status %q", prStatus(m))
	}
	preparedView(m)
	for _, msg := range []tea.MouseMsg{
		{X: 60, Y: 15, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress},
		{X: 60, Y: 15, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress},
		{X: 60, Y: 15, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease},
	} {
		m.Update(msg)
	}
	if !m.workspace.pr.on || prSelected(t, m) != 101 {
		t.Fatalf("a mouse event reached the PR list: on %t, selected #%d", m.workspace.pr.on, prSelected(t, m))
	}
}

func TestPopupSectionsAndSummary(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	lines := chLines(rig.m)
	if len(lines) < 3 || lines[0] != "CI checks: acme/web#101 at abcdef0" {
		t.Fatalf("header %q", lines)
	}
	if lines[1] != "3 failed, 1 cancelled, 2 running, 2 passed, 1 skipped" {
		t.Errorf("summary %q", lines[1])
	}
	want := []string{
		"failed (3)", "F ci/legacy (status) error", "F lint failure 1m 12s", "F Wiz IaC failure 5s",
		"cancelled (1)", "/ release cancelled 30s",
		"running (2)", "~ deploy preview queued", "~ e2e in progress running 3m",
		"passed and skipped (3)", "+ build success 45s", "- docs skipped", "+ unit success 2m 5s",
	}
	if got := chRows(rig.m); !slices.Equal(got, want) {
		t.Errorf("rows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	rig.m.prefs.glyphMode = presentation.GlyphModeAdvanced
	text := chText(rig.m)
	for _, g := range []string{"🔴", "🚫", "🟡", "🟢", "⚪"} {
		if !strings.Contains(text, g) {
			t.Errorf("the advanced glyph mode paints no %s:\n%s", g, text)
		}
	}
	if strings.ContainsRune(text, '\ufe0f') {
		t.Error("the popup draws U+FE0F")
	}
}

func TestPopupSummaryLineForDoneEmptyAndSuperseded(t *testing.T) {
	for _, c := range []struct {
		set  github.CheckSet
		want string
	}{
		{chDone(), "1 failed, 1 passed"},
		{github.CheckSet{Head: prChecksHead}, "no checks on this commit"},
		{github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
			chCR("deploy", "COMPLETED", "CANCELLED", 1, 3*time.Minute, time.Second),
			chCR("deploy", "COMPLETED", "SUCCESS", 2, time.Minute, time.Second),
		}}, "1 passed, 1 superseded"},
	} {
		rig := newChRig(t, chOK(c.set))
		rig.open()
		if got := chLines(rig.m)[1]; got != c.want {
			t.Errorf("summary %q, want %q", got, c.want)
		}
	}
}

func TestCursorStartsOnTheFirstFailedRow(t *testing.T) {
	set := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("a-build", "COMPLETED", "SUCCESS", 1, time.Minute, time.Second),
		chCR("z-lint", "COMPLETED", "FAILURE", 2, time.Minute, time.Second),
		chCR("m-deploy", "COMPLETED", "CANCELLED", 3, time.Minute, time.Second),
	}}
	rig := newChRig(t, chOK(set))
	rig.open()
	if got := rig.selected(); got != "z-lint" {
		t.Errorf("selected %q, want the first failed check", got)
	}
	rig.key("j")
	if got := rig.selected(); got != "m-deploy" {
		t.Errorf("j: selected %q, want the cancelled check", got)
	}
	rig = newChRig(t, chOK(chMany(3)))
	rig.open()
	if got := rig.selected(); got != "check-00" {
		t.Errorf("nothing failed: selected %q, want the first row", got)
	}
}

func TestCursorSurvivesAReadByJobID(t *testing.T) {
	first := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("a-lint", "COMPLETED", "FAILURE", 1, time.Minute, time.Second),
		chCR("b-unit", "COMPLETED", "FAILURE", 2, time.Minute, time.Second),
		chCR("c-e2e", "IN_PROGRESS", "", 3, time.Minute, 0),
	}}
	second := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("0-new", "COMPLETED", "FAILURE", 9, time.Minute, time.Second),
		first.Checks[0], first.Checks[1], first.Checks[2],
	}}
	rig := newChRig(t, chOK(first), chOK(second))
	rig.open()
	rig.key("j")
	if got := rig.selected(); got != "b-unit" {
		t.Fatalf("selected %q before the read", got)
	}
	rig.fire("ui.prChecksPollMsg")
	if got := rig.selected(); got != "b-unit" {
		t.Errorf("after a read that adds a row above: selected %q, want the same job", got)
	}
	third := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{first.Checks[0], first.Checks[2], second.Checks[0]}}
	third.Checks = append(third.Checks, chCR("b-unit", "COMPLETED", "FAILURE", 2, time.Second, time.Second))
	third.Checks[3].JobID = 999
	rig.answers = []chAnswer{chOK(third)}
	rig.fire("ui.prChecksPollMsg")
	if got := rig.selected(); got != "b-unit" {
		t.Errorf("after a re-run gave the check a new job id: selected %q, want it kept by name", got)
	}
}

func TestKeysMoveScrollAndClose(t *testing.T) {
	rig := newChRig(t, chOK(chMany(40)))
	rig.open()
	rig.m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	s := rig.popup()
	visible := func(name string) bool { return strings.Contains(chText(rig.m), name) }
	for i := range 40 {
		if want := fmt.Sprintf("check-%02d", i); rig.selected() != want || !visible(want) {
			t.Fatalf("cursor on %q, visible %t, want %s on screen", rig.selected(), visible(want), want)
		}
		rig.key("j")
	}
	if rig.selected() != "check-39" {
		t.Errorf("j past the end: %q, want the last row", rig.selected())
	}
	rig.key("k", "up")
	if rig.selected() != "check-37" {
		t.Errorf("k, up: %q", rig.selected())
	}
	rig.key("g", "g")
	if rig.selected() != "check-00" {
		t.Errorf("gg: %q", rig.selected())
	}
	rig.key("g", "j")
	if rig.selected() == "check-00" && s.cursor == 0 {
		t.Errorf("g then j did not move")
	}
	rig.key("g", "g", "down")
	if rig.selected() != "check-01" {
		t.Errorf("down: %q", rig.selected())
	}
	rig.key("G")
	if rig.selected() != "check-39" || !visible("check-39") {
		t.Errorf("G: %q", rig.selected())
	}
	rig.key("ctrl+u")
	up := s.cursor
	if up >= 39 || up < 20 {
		t.Errorf("ctrl+u moved to %d from 39, want about half a page", 39-up)
	}
	rig.key("ctrl+d")
	if s.cursor != 39 {
		t.Errorf("ctrl+d from %d: %d, want the end", up, s.cursor)
	}
	before := len(rig.argv())
	for _, k := range []string{"a", "m", "d", "H", "l", "z", "tab", "1", "2", "space", "?", "/", "h", "s", "p"} {
		rig.key(k)
	}
	if !rig.popupOpen() || prSelected(t, rig.m) != 101 || len(rig.m.surfaces) != 1 || len(rig.argv()) != before || !rig.m.workspace.pr.on {
		t.Fatalf("a key outside the popup's table did something: surfaces %d, selected #%d", len(rig.m.surfaces), prSelected(t, rig.m))
	}
	rig.key("x")
	if rig.popupOpen() {
		t.Error("x did not close the popup")
	}
	rig.key("c")
	rig.key("esc")
	if rig.popupOpen() || !rig.m.workspace.pr.on {
		t.Error("esc did not close the popup alone")
	}
}

func chResize(m *Model, w, h int) { m.Update(tea.WindowSizeMsg{Width: w, Height: h}) }

// chLong has a name wider than any card, a status context, a very long run
// and a name of wide characters.
func chLong() github.CheckSet {
	return github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR(strings.Repeat("a-very-long-check-name-", 12), "COMPLETED", "FAILURE", 301, 75*time.Minute, 62*time.Minute),
		chSC("ci/"+strings.Repeat("legacy-status-", 10), "PENDING"),
		chCR("日本語のチェック名前とても長い名前の確認", "COMPLETED", "SUCCESS", 302, time.Minute, time.Second),
		chCR("e2e", "IN_PROGRESS", "", 303, 75*time.Minute, 0),
	}, Warnings: []string{"showing the first 100 checks"}}
}

func TestPopupWidthSafeAt29And80Columns(t *testing.T) {
	for _, mode := range []presentation.GlyphMode{presentation.GlyphModeBasic, presentation.GlyphModeAdvanced} {
		for _, w := range []int{29, 40, 60, 80, 200} {
			for _, h := range []int{10, 14, 24} {
				for _, set := range []github.CheckSet{chMixed(), chLong()} {
					for _, keys := range [][]string{nil, {"f"}, {"r"}, {"j", "j", "G"}} {
						label := fmt.Sprintf("mode %s %dx%d keys %v", mode, w, h, keys)
						rig := newChRig(t, chOK(set))
						rig.m.prefs.glyphMode = mode
						chResize(rig.m, w, h)
						rig.open()
						rig.key(keys...)
						for _, l := range strings.Split(ansi.Strip(preparedView(rig.m)), "\n") {
							if sw := ansi.StringWidth(l); sw > w {
								t.Fatalf("%s: a frame line is %d cells wide: %q", label, sw, l)
							}
						}
						if strings.Count(preparedView(rig.m), "\n")+1 > h {
							t.Fatalf("%s: the frame is taller than the terminal", label)
						}
					}
				}
			}
		}
	}
	rig := newChRig(t, chOK(chLong()))
	chResize(rig.m, 80, 30)
	rig.open()
	text := chText(rig.m)
	for _, want := range []string{"warning: showing the first 100 checks", "…", "(status)", "running 1h 15m", "1h 2m"} {
		if !strings.Contains(text, want) {
			t.Errorf("80 columns: no %q in\n%s", want, text)
		}
	}
}

func TestPopupFooterIsTheBriefsAtItsWidth(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	chResize(rig.m, 120, 40)
	rig.open()
	want := "x close  enter Re-run job  f Re-run failed  r Re-run all  o job  O run  j/k move"
	if got := chText(rig.m); !strings.Contains(got, want) {
		t.Errorf("footer\n%s\nwant %q", got, want)
	}
}

func TestPopupShowsReadingBeforeTheFirstReadLands(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	prGoTo(t, rig.m, "1", 101)
	cmd := rig.send(chKey("c"))
	text := chText(rig.m)
	if !strings.Contains(text, "CI checks: acme/web#101 at abcdef0") || !strings.Contains(text, "reading checks...") {
		t.Errorf("before the read:\n%s", text)
	}
	rig.key("enter", "f", "r", "o")
	if rig.say() != "checks not read yet" || len(rig.m.surfaces) != 1 {
		t.Errorf("a write before the first read: said %q", rig.say())
	}
	rig.run(cmd)
	if strings.Contains(chText(rig.m), "reading checks...") {
		t.Errorf("the read did not replace the placeholder")
	}
}

func TestPopupHostileCheckNamesNeverReachTheTerminal(t *testing.T) {
	hostile := []string{
		"esc\x1b[2J\x1b[31mred\x1b[0m", "osc\x1b]52;c;aGVsbG8=\x07copy", "cr\rreturn", "new\nline", "tab\there",
		"bidi‮evil", strings.Repeat("x", 500), "wide 日本語 🔴🚫 é", "nul\x00byte", "c1\u009b31m",
	}
	var checks []domain.CheckDetail
	for i, name := range hostile {
		checks = append(checks, chCR(name, "COMPLETED", "FAILURE", int64(400+i), time.Minute, time.Second))
	}
	checks = append(checks, chSC("ctx\x1b]52;c;aGk=\x07\r\nstatus", "FAILURE"))
	set := github.CheckSet{Head: prChecksHead, Checks: checks, Warnings: []string{"warn\x1b[31m\nsecond\x1b]52;c;x\x07"}}
	for _, w := range []int{29, 80, 120} {
		rig := newChRig(t, chOK(set))
		chResize(rig.m, w, 60)
		rig.open()
		frame := preparedView(rig.m)
		for _, bad := range []string{"\x1b]", "\r", "\x00", "‮", "\u009b", "\x1b[2J", "aGVsbG8="} {
			if strings.Contains(ansi.Strip(frame), bad) || (bad != "\x1b[2J" && strings.Contains(frame, bad)) {
				t.Errorf("width %d: the frame carries %q", w, bad)
			}
		}
		for _, l := range strings.Split(ansi.Strip(frame), "\n") {
			if ansi.StringWidth(l) > w {
				t.Fatalf("width %d: a line is %d cells wide: %q", w, ansi.StringWidth(l), l)
			}
		}
		for _, r := range ansi.Strip(frame) {
			if unicode.IsControl(r) && r != '\n' {
				t.Fatalf("width %d: control character %q in the frame", w, r)
			}
		}
		rig.key("f")
		card := prCard(t, rig.m)
		for _, line := range card.lines(60) {
			for _, r := range line {
				if unicode.IsControl(r) {
					t.Errorf("the card line %q holds control character %q", line, r)
				}
			}
		}
		rig.key("n")
		rig.moveTo("new\nline")
		rig.key("o")
		if prHasControl(rig.say()) || strings.Contains(rig.say(), "52") {
			t.Errorf("the status holds %q", rig.say())
		}
	}
}

func TestPopupHostileErrorAndStatusTextStaysOnOneCleanLine(t *testing.T) {
	rig := newChRig(t, chAnswer{err: fmt.Errorf("bad\x1b]52;c;aGk=\x07\r thing\nsecond")})
	rig.open()
	text := chText(rig.m)
	if !strings.Contains(text, "could not read checks: bad") || strings.Contains(text, "second") || strings.Contains(text, "aGk=") {
		t.Errorf("hostile error text:\n%s", text)
	}
	if frame := preparedView(rig.m); strings.Contains(frame, "\x1b]52") || strings.Contains(frame, "\r") {
		t.Errorf("the frame carries the hostile bytes")
	}
}

func TestPopupWheelAndClickWork(t *testing.T) {
	rig := newChRig(t, chOK(chMany(30)))
	chResize(rig.m, 100, 24)
	rig.open()
	preparedView(rig.m)
	wheel := func(b tea.MouseButton) {
		rig.m.Update(tea.MouseMsg{X: 50, Y: 12, Button: b, Action: tea.MouseActionPress})
		preparedView(rig.m)
	}
	wheel(tea.MouseButtonWheelDown)
	wheel(tea.MouseButtonWheelDown)
	if rig.selected() != "check-02" && rig.selected() != "check-01" {
		t.Errorf("the wheel down moved to %q", rig.selected())
	}
	moved := rig.popup().cursor
	wheel(tea.MouseButtonWheelUp)
	if rig.popup().cursor >= moved {
		t.Errorf("the wheel up did not move up from %d: %d", moved, rig.popup().cursor)
	}
	rig.key("g", "g")
	for range 25 {
		wheel(tea.MouseButtonWheelDown)
	}
	if !strings.Contains(chText(rig.m), rig.selected()) {
		t.Errorf("the wheel scrolled the selected row %q out of view", rig.selected())
	}
	rig.key("g", "g")
	frame := strings.Split(chFrame(rig.m), "\n")
	row := func(name string) (x, y int) {
		for y, l := range frame {
			if i := strings.Index(l, name); i >= 0 {
				return ansi.StringWidth(l[:i]), y
			}
		}
		t.Fatalf("no %q in\n%s", name, strings.Join(frame, "\n"))
		return 0, 0
	}
	x, y := row("check-03")
	rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if rig.selected() != "check-03" {
		t.Errorf("a click selected %q, want check-03", rig.selected())
	}
	rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if len(rig.m.surfaces) != 1 || len(rig.calls()) != 0 {
		t.Errorf("a second click on the row did more than select: stack %d, calls %v", len(rig.m.surfaces), rig.calls())
	}
	hx, hy := row("CI checks: ")
	rig.m.Update(tea.MouseMsg{X: hx, Y: hy, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	rig.m.Update(tea.MouseMsg{X: hx, Y: hy, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if rig.selected() != "check-03" || len(rig.calls()) != 0 {
		t.Errorf("a click on the header changed the selection: %q", rig.selected())
	}
}

func TestPopupClicksOutsideDoNothingHarmful(t *testing.T) {
	for _, p := range [][2]int{{0, 0}, {119, 0}, {0, 33}, {119, 33}, {2, 10}} {
		rig := newChRig(t, chOK(chMixed()))
		rig.open()
		preparedView(rig.m)
		before := prSelected(t, rig.m)
		rig.m.Update(tea.MouseMsg{X: p[0], Y: p[1], Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
		rig.m.Update(tea.MouseMsg{X: p[0], Y: p[1], Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		rig.m.Update(tea.MouseMsg{X: p[0], Y: p[1], Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
		preparedView(rig.m)
		if prSelected(t, rig.m) != before || len(rig.calls()) != 0 || !rig.m.workspace.pr.on || len(rig.fake.Calls) != 0 {
			t.Errorf("a click at %v reached the list or a write: selected #%d, calls %v", p, prSelected(t, rig.m), rig.calls())
		}
	}
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	preparedView(rig.m)
	rig.m.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	rig.m.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	if len(rig.calls()) != 0 || len(rig.m.surfaces) > 1 {
		t.Errorf("a click off the card sent a write or left it open: calls %v, stack %d", rig.calls(), len(rig.m.surfaces))
	}
}

func TestPopupClickOnAFooterKeyPressesIt(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	chResize(rig.m, 120, 40)
	rig.open()
	preparedView(rig.m)
	lines := strings.Split(chFrame(rig.m), "\n")
	for y, l := range lines {
		if i := strings.Index(l, "x close"); i >= 0 {
			x := ansi.StringWidth(l[:i])
			rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
			rig.m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
			if rig.popupOpen() {
				t.Errorf("a click on the x close hint did not close the popup")
			}
			return
		}
	}
	t.Fatal("no x close hint painted")
}
