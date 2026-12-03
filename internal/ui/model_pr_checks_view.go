package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uisurface "github.com/YoanWai/agent-manager/internal/ui/surface"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	prStatusMark   = " (status)"
	prMinCheckName = 8
	prRowMargin    = "  "
	prRowCursor    = "> "
	prMaxPopup     = 120
	prMinPopup     = 12
)

var prCheckSections = []struct {
	title  string
	groups []domain.CheckGroup
}{
	{"failed", []domain.CheckGroup{domain.CheckFailed}},
	{"cancelled", []domain.CheckGroup{domain.CheckCancelled}},
	{"running", []domain.CheckGroup{domain.CheckRunning}},
	{"passed and skipped", []domain.CheckGroup{domain.CheckPassed, domain.CheckSkipped, domain.CheckSuperseded}},
}

var prCheckGroupOrder = []domain.CheckGroup{
	domain.CheckFailed, domain.CheckCancelled, domain.CheckRunning, domain.CheckPassed, domain.CheckSkipped, domain.CheckSuperseded,
}

var prCheckGroupWords = map[domain.CheckGroup]string{
	domain.CheckFailed: "failed", domain.CheckCancelled: "cancelled", domain.CheckRunning: "running",
	domain.CheckPassed: "passed", domain.CheckSkipped: "skipped", domain.CheckSuperseded: "superseded",
}

// prCheckGlyphs are the emoji and the ASCII mark of each group. A superseded
// cancelled check keeps the cancelled glyph.
var prCheckGlyphs = map[domain.CheckGroup][2]string{
	domain.CheckFailed:     {"🔴", "F"},
	domain.CheckCancelled:  {"🚫", "/"},
	domain.CheckRunning:    {"🟡", "~"},
	domain.CheckPassed:     {"🟢", "+"},
	domain.CheckSkipped:    {"⚪", "-"},
	domain.CheckSuperseded: {"🚫", "/"},
}

// prCheckRow is a check with its group among the checks of its head.
type prCheckRow struct {
	domain.CheckDetail
	group domain.CheckGroup
}

// prCheckSectionsOf sorts the checks into prCheckSections, alphabetical inside each.
func prCheckSectionsOf(checks []domain.CheckDetail) [][]prCheckRow {
	out := make([][]prCheckRow, len(prCheckSections))
	groups := domain.Groups(checks)
	for i, c := range checks {
		for s, sec := range prCheckSections {
			if slices.Contains(sec.groups, groups[i]) {
				out[s] = append(out[s], prCheckRow{c, groups[i]})
			}
		}
	}
	for _, g := range out {
		slices.SortStableFunc(g, func(a, b prCheckRow) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}
	return out
}

func prCheckRows(checks []domain.CheckDetail) []prCheckRow {
	return slices.Concat(prCheckSectionsOf(checks)...)
}

// rows is the checks in the order the popup shows them; the cursor indexes it.
func (s *prChecksSurface) rows() []prCheckRow {
	if s.set == nil {
		return nil
	}
	return prCheckRows(s.set.Checks)
}

// prStartCursor is the first failed or cancelled check, else the first row.
func prStartCursor(rows []prCheckRow) int {
	for i, c := range rows {
		if c.group == domain.CheckFailed || c.group == domain.CheckCancelled {
			return i
		}
	}
	return 0
}

// prKeepCursor keeps the cursor on the same check across a read: by job id,
// then by kind and name (a re-run gives the check a new job id), else on the
// same index; the first read starts it on the first failed or cancelled check.
func prKeepCursor(old *github.CheckSet, cursor int, next *github.CheckSet) int {
	rows := prCheckRows(next.Checks)
	if old == nil {
		return prStartCursor(rows)
	}
	prev := prCheckRows(old.Checks)
	if cursor >= 0 && cursor < len(prev) {
		for _, id := range []func(domain.CheckDetail) string{prCheckID, prCheckKindName} {
			want := id(prev[cursor].CheckDetail)
			for i, c := range rows {
				if id(c.CheckDetail) == want {
					return i
				}
			}
		}
	}
	return max(0, min(cursor, len(rows)-1))
}

func prCheckKindName(c domain.CheckDetail) string { return string(c.Kind) + "\x00" + c.Name }

func prCheckID(c domain.CheckDetail) string {
	if c.JobID > 0 {
		return strconv.FormatInt(c.JobID, 10)
	}
	return prCheckKindName(c)
}

func prChecksSummary(checks []domain.CheckDetail) string {
	if len(checks) == 0 {
		return prNoChecks
	}
	n := map[domain.CheckGroup]int{}
	for _, g := range domain.Groups(checks) {
		n[g]++
	}
	var parts []string
	for _, g := range prCheckGroupOrder {
		if n[g] > 0 {
			parts = append(parts, strconv.Itoa(n[g])+" "+prCheckGroupWords[g])
		}
	}
	return strings.Join(parts, ", ")
}

// prChecksWidth is the popup's width: the terminal less a margin, capped so a
// wide one centers it.
func prChecksWidth(cols int) int {
	return max(min(prMaxPopup, cols-4), prMinPopup)
}

// hints are the card's keys: the re-runs only where they work, as the list's
// footer does.
func (s *prChecksSurface) hints() [][2]string {
	pr := &s.m.workspace.pr
	out := [][2]string{{"x", "close"}}
	if !s.m.prReadOnly() && pr.busy[s.key] == "" {
		out = append(out, [2]string{"enter", "Re-run job"}, [2]string{"f", "Re-run failed"}, [2]string{"r", "Re-run all"})
	}
	return append(out, [2]string{"o", "job"}, [2]string{"O", "run"}, [2]string{"j/k", "move"})
}

// messages are the popup's foot: the moved head or the PR that left, a failed
// read, GitHub's warnings, then the last thing the popup said.
func (s *prChecksSurface) messages() []string {
	var out []string
	if s.note != "" {
		out = append(out, s.note)
	}
	if s.readErr != "" {
		out = append(out, s.readErr)
	}
	if s.set != nil {
		for _, w := range s.set.Warnings {
			out = append(out, "warning: "+list.OneLine(prFirstLine(w)))
		}
	}
	if say := s.m.workspace.pr.list.Transient(); say != "" {
		out = append(out, say)
	}
	return out
}

type prChecksFrame struct {
	width, inner, room int
	head, foot         []string
	hints              [][2]string
	body               []prCheckLine
	top                int
}

// prCheckLine is a body line and the row on it, -1 on a section's title.
type prCheckLine struct {
	text string
	row  int
}

func prWrapTo(s string, w int) []string {
	out := strings.Split(ansi.Wrap(list.OneLine(s), max(w, 1), ""), "\n")
	for i, l := range out {
		out[i] = ansi.Truncate(l, max(w, 1), "…")
	}
	return out
}

// frame lays the popup out in the room the terminal gives it: the head
// (header, summary), the foot (messages), and the room left for the check
// rows. When it is short the summary goes first, then the header, then the
// messages, keeping two body lines (a separator and the selected row).
func (s *prChecksSurface) frame(h uisurface.Host) prChecksFrame {
	cols, height := h.Size()
	f := prChecksFrame{width: prChecksWidth(cols)}
	f.inner = uiframe.CardInnerWidth(f.width)
	f.hints = s.hints()
	chrome := 5 + lipgloss.Height(uiframe.LegendInline(f.hints, f.inner, uiframe.LiveCap(s.m.prefs.glyphMode)))
	if s.m.errBar.text != "" {
		chrome += 2
	}
	avail := max(height-chrome, 1)

	header := prWrapTo(fmt.Sprintf("CI checks: %s at %s", s.ref(), prShortSHA(s.pr.HeadOID)), f.inner)
	var summary, msgs []string
	if s.set != nil {
		summary = prWrapTo(prChecksSummary(s.set.Checks), f.inner)
	}
	for _, m := range s.messages() {
		msgs = append(msgs, prWrapTo(m, f.inner)...)
	}
	f.body = s.bodyLines(f.inner)
	want := min(2, len(f.body))
	size := func() int { return len(header) + len(summary) + len(msgs) }
	for size()+want > avail {
		switch {
		case len(summary) > 0:
			summary = summary[:len(summary)-1]
		case len(header) > 1:
			header = []string{ansi.Truncate(strings.Join(header, " "), f.inner, "…")}
		case len(header) > 0:
			header = nil
		case len(msgs) > 0:
			msgs = msgs[:len(msgs)-1]
		default:
			avail = size() + want
		}
	}
	styles := uihelp.CurrentStyles()
	for _, l := range header {
		f.head = append(f.head, styles.Section.Render(l))
	}
	for _, l := range summary {
		f.head = append(f.head, styles.Muted.Render(l))
	}
	for _, l := range msgs {
		f.foot = append(f.foot, styles.Muted.Render(l))
	}
	f.room = max(0, avail-size())
	f.top = s.scrollTo(f.body, f.room)
	return f
}

// scrollTo moves top only as far as the cursor's line needs to be shown in
// room lines, taking the section's title along when the cursor is on a
// section's first row.
func (s *prChecksSurface) scrollTo(body []prCheckLine, room int) int {
	line, first := 0, false
	for i, l := range body {
		if l.row == s.cursor {
			line = i
			first = i == 0 || body[i-1].row < 0
		}
	}
	top := s.top
	switch {
	case room <= 0:
		return 0
	case line < top || (first && line-1 < top):
		top = line
		if first {
			top--
		}
	case line >= top+room:
		top = line - room + 1
	}
	s.top = min(max(0, top), max(0, len(body)-room))
	return s.top
}

type prCheckCols struct{ glyph, name, state, dur int }

// columns gives the name the room left; the duration goes first, then the
// state word, when the name would fall under prMinCheckName.
func (s *prChecksSurface) columns(checks []domain.CheckDetail, inner int) prCheckCols {
	c := prCheckCols{}
	emoji := s.m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced
	for _, g := range prCheckGlyphs {
		c.glyph = max(c.glyph, ansi.StringWidth(prPick(g, emoji)))
	}
	for _, ch := range checks {
		c.state = max(c.state, ansi.StringWidth(prCheckState(ch)))
		c.dur = max(c.dur, ansi.StringWidth(prCheckDuration(ch)))
	}
	name := func() int {
		w := inner - len(prRowMargin) - c.glyph - 1
		if c.state > 0 {
			w -= c.state + 1
		}
		if c.dur > 0 {
			w -= c.dur + 1
		}
		return w
	}
	if name() < prMinCheckName {
		c.dur = 0
	}
	if name() < prMinCheckName {
		c.state = 0
	}
	c.name = max(1, name())
	return c
}

func prPick(g [2]string, emoji bool) string {
	if emoji {
		return g[0]
	}
	return g[1]
}

// bodyLines are the sections in order, each under a plain title, and the row
// on each line.
func (s *prChecksSurface) bodyLines(inner int) []prCheckLine {
	styles := uihelp.CurrentStyles()
	if s.set == nil {
		if s.readErr != "" || s.note != "" {
			return nil
		}
		return []prCheckLine{{text: styles.Muted.Render(prChecksReading), row: -1}}
	}
	cols := s.columns(s.set.Checks, inner)
	emoji := s.m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced
	cursor := max(0, min(s.cursor, len(s.set.Checks)-1))
	var out []prCheckLine
	i := 0
	for n, g := range prCheckSectionsOf(s.set.Checks) {
		if len(g) == 0 {
			continue
		}
		out = append(out, prCheckLine{text: styles.Subtle.Render(ansi.Truncate(fmt.Sprintf("%s (%d)", prCheckSections[n].title, len(g)), inner, "…")), row: -1})
		for _, c := range g {
			text := prCheckText(c.CheckDetail, prPick(prCheckGlyphs[c.group], emoji), cols)
			if i == cursor {
				text = lipgloss.NewStyle().Bold(true).Render(prRowCursor + text)
			} else {
				text = prRowMargin + text
			}
			out = append(out, prCheckLine{text: ansi.Truncate(text, inner, "…"), row: i})
			i++
		}
	}
	return out
}

// prCheckText is a row without its margin: glyph, name, state word and duration.
func prCheckText(ch domain.CheckDetail, glyph string, c prCheckCols) string {
	out := prPadTo(glyph, c.glyph) + " " + prFit(prCheckName(ch, c.name), c.name)
	if c.state > 0 {
		out += " " + prFit(prCheckState(ch), c.state)
	}
	if c.dur > 0 {
		d := prCheckDuration(ch)
		out += " " + strings.Repeat(" ", max(0, c.dur-ansi.StringWidth(d))) + d
	}
	return out
}

func prPadTo(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func prFit(s string, w int) string { return prPadTo(ansi.Truncate(s, w, "…"), w) }

// prCheckName marks a status context with (status), kept when the name is cut.
func prCheckName(ch domain.CheckDetail, w int) string {
	name := list.OneLine(ch.Name)
	if ch.Kind != domain.StatusContext {
		return name
	}
	mark := ansi.StringWidth(prStatusMark)
	if ansi.StringWidth(name)+mark <= w || w <= mark+1 {
		return name + prStatusMark
	}
	return ansi.Truncate(name, w-mark, "…") + prStatusMark
}

func prCheckState(ch domain.CheckDetail) string {
	s := ch.Conclusion
	if ch.Kind == domain.CheckRun && ch.Running() {
		s = ch.Status
	}
	if s == "" {
		return "unknown"
	}
	return list.OneLine(strings.ToLower(strings.ReplaceAll(s, "_", " ")))
}

// prCheckDuration is a completed check run's run time, or a running one's
// time since it started.
func prCheckDuration(ch domain.CheckDetail) string {
	if ch.Kind != domain.CheckRun || ch.StartedAt.IsZero() {
		return ""
	}
	if ch.Running() {
		return "running " + prElapsed(prNow().Sub(ch.StartedAt))
	}
	if ch.CompletedAt.IsZero() || ch.CompletedAt.Before(ch.StartedAt) {
		return ""
	}
	return prRunTime(ch.CompletedAt.Sub(ch.StartedAt))
}

func prRunTime(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	switch {
	case s < 60:
		return strconv.Itoa(s) + "s"
	case s < 3600:
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %dm", s/3600, s%3600/60)
}

func prElapsed(d time.Duration) string {
	s := max(0, int(d/time.Second))
	switch {
	case s < 60:
		return strconv.Itoa(s) + "s"
	case s < 3600:
		return strconv.Itoa(s/60) + "m"
	}
	return fmt.Sprintf("%dh %dm", s/3600, s%3600/60)
}

func prShortSHA(sha string) string {
	if sha = list.OneLine(sha); sha == "" {
		return "unknown head"
	}
	return sha[:min(7, len(sha))]
}

func (s *prChecksSurface) View(h uisurface.Host, _ string) string {
	f := s.frame(h)
	window := f.body[min(f.top, len(f.body)):min(len(f.body), f.top+f.room)]
	lines := slices.Clone(f.head)
	s.hit = s.hit[:0]
	for range f.head {
		s.hit = append(s.hit, -1)
	}
	for _, l := range window {
		lines = append(lines, l.text)
		s.hit = append(s.hit, l.row)
	}
	lines = append(lines, f.foot...)
	return h.CardSized(f.width, "checks", strings.Join(lines, "\n"), f.hints)
}
