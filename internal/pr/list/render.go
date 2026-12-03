package list

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

const (
	staleBanner = "stale: showing cached PRs until the next refresh lands"
	maxWarnings = 3
	emptyView   = "no PRs in this view"
)

func headerText(st classify.State, n int, emoji bool) string {
	return fmt.Sprintf("%s %s (%d)", icon(st, emoji), StateName(st), n)
}

type bodyLine struct {
	header string
	idx    int // index into the visible rows, -1 for a header
}

// Lines paints the tab line, the banners, then the body window of at most height lines in all.
// It keeps the cursor row inside the window and the window where it was otherwise.
func (l *List) Lines(width, height int) []Line {
	l.lineKeys, l.bodyH = nil, 0
	if width <= 0 || height <= 0 {
		return nil
	}
	out := []Line{{Text: l.tabLine(width)}}
	keys := []string{""}
	banners := l.banners(width)
	if room := height - 2; len(banners) > room {
		banners = banners[:max(room, 0)]
	}
	for _, b := range banners {
		out = append(out, b)
		keys = append(keys, "")
	}
	status := l.statusLines(width, min(maxStatusLines, height-len(out)-1))
	bodyH := height - len(out) - len(status)
	l.bodyH = bodyH
	defer func() { l.lineKeys = keys }()
	if bodyH <= 0 {
		return out
	}
	// finish pads so the status lines end the window; with none reserved, the selected row's own
	// status takes the lines a short body leaves free, if any.
	finish := func() []Line {
		if len(status) == 0 {
			status = l.rowStatusLines(width, height-len(out))
		}
		if len(status) == 0 {
			return out
		}
		for len(out) < height-len(status) {
			out = append(out, Line{})
			keys = append(keys, "")
		}
		for _, s := range status {
			out = append(out, s)
			keys = append(keys, "")
		}
		return out
	}

	rows := l.visible(l.view)
	if len(rows) == 0 {
		text := emptyView
		if l.query != "" {
			text = "no PRs match /" + l.query
		}
		out = append(out, Line{Text: paint(l.sty.dim, truncate(text, width, "…"))})
		keys = append(keys, "")
		return finish()
	}
	body, cursorAt := l.body(rows)
	l.scroll(body, cursorAt, bodyH)
	cols := layout(width, rows, l.opts.Emoji, l.repoCount(), l.view == Others)
	top := l.top[l.view]
	for _, b := range body[top:min(top+bodyH, len(body))] {
		if b.idx < 0 {
			out = append(out, Line{Text: l.headerLine(b.header, width)})
			keys = append(keys, "")
			continue
		}
		selected := b.idx == l.cursor[l.view]
		line := Line{Text: l.rowLine(rows[b.idx], cols, width, selected)}
		if selected {
			line.Tone = l.pal.Selected
		}
		out = append(out, line)
		keys = append(keys, rows[b.idx].key)
	}
	return finish()
}

// body lists the header and row lines of the rows and the line the cursor row is on.
func (l *List) body(rows []row) (body []bodyLine, cursorAt int) {
	counts := map[classify.State]int{}
	for _, r := range rows {
		counts[r.item.State]++
	}
	var last classify.State
	for i, r := range rows {
		if i == 0 || r.item.State != last {
			last = r.item.State
			body = append(body, bodyLine{header: headerText(last, counts[last], l.opts.Emoji), idx: -1})
		}
		if i == l.cursor[l.view] {
			cursorAt = len(body)
		}
		body = append(body, bodyLine{idx: i})
	}
	return body, cursorAt
}

// scroll moves the stored top only when the cursor row would leave the window; reaching up to the
// first row of a group brings its header along.
func (l *List) scroll(body []bodyLine, cursorAt, h int) {
	top := l.top[l.view]
	if cursorAt < top {
		top = cursorAt
		if top > 0 && body[top-1].idx < 0 {
			top--
		}
	}
	if cursorAt >= top+h {
		top = cursorAt - h + 1
	}
	l.top[l.view] = max(0, min(top, len(body)-h))
}

func (l *List) tabLine(width int) string {
	others, own := l.Counts()
	tab := func(v View, label string, n int) (string, int) {
		s := label + " (" + strconv.Itoa(n) + ")"
		if v == l.view {
			return paint(l.sty.tabOn, s), sw(s)
		}
		return paint(l.sty.tabOff, s), sw(s)
	}
	a, aw := tab(Others, "others' PRs", others)
	b, _ := tab(Own, "my PRs", own)
	l.tabSplit = aw + 1
	return truncate(a+"  "+b, width, "…")
}

func (l *List) headerLine(text string, width int) string {
	return paint(l.sty.header, truncate(text, width, "…"))
}

func (l *List) banners(width int) []Line {
	var out []Line
	add := func(text string, st lipgloss.Style) {
		out = append(out, Line{Text: paint(st, truncate(text, width, "…"))})
	}
	b := l.banner
	if b.Err != "" {
		add("error: "+OneLine(firstLine(b.Err)), l.sty.errored)
	}
	if b.Stale {
		add(staleBanner, l.sty.waiting)
	}
	for i, w := range b.Warnings {
		if i == maxWarnings {
			add(fmt.Sprintf("warning: %d more", len(b.Warnings)-maxWarnings), l.sty.waiting)
			break
		}
		add("warning: "+OneLine(firstLine(w)), l.sty.waiting)
	}
	return out
}

// rowLine is one PR: marker, state icon, repo#N, size, title, author, badges.
func (l *List) rowLine(r row, c columns, width int, selected bool) string {
	pr := r.item.PR
	name, meta := l.sty.name, l.sty.meta
	if r.hidden {
		name, meta = l.sty.dim, l.sty.dim
	}
	mark := " "
	if selected {
		name, meta = l.sty.nameSel, l.sty.metaSel
		mark = paint(l.sty.marker, marker)
	}
	var b strings.Builder
	b.WriteString(mark)
	if c.icon > 0 {
		b.WriteString(paint(name, fit(icon(r.item.State, l.opts.Emoji), c.icon)+" "))
	}
	label := "#" + strconv.Itoa(pr.Number)
	if c.repo >= 0 {
		label = truncate(OneLine(repoShort(pr.Repo)), c.repo, "…") + label
	}
	b.WriteString(paint(name, fit(label, max(c.repo, 0)+c.num)+" "))
	if c.size > 0 {
		s := sizeText(r)
		b.WriteString(paint(meta, strings.Repeat(" ", max(0, c.size-sw(s)))+s+" "))
	}
	var rest []string
	busy := l.busyCell(r, c, width)
	if c.title > 0 {
		rest = append(rest, paint(name, fit(OneLine(pr.Title), c.title-busy.take)))
	}
	if c.author > 0 {
		rest = append(rest, paint(meta, fit(OneLine(pr.Author.Login), c.author)))
	}
	if c.badges > 0 {
		rest = append(rest, l.badgeCell(r, busy, meta))
	}
	b.WriteString(strings.Join(rest, " "))
	return truncate(b.String(), width, "")
}

// busyCell is how a busy row shows its verb. The columns are shared and never widen for it: the
// row takes the cells it needs from its own title, down to minTitle, or from the cells a missing
// title leaves free, and cuts the verb to what it got. The verb replaces the session glyph.
type busyCell struct {
	verb string
	gap  string
	take int
}

func (l *List) busyCell(r row, c columns, width int) busyCell {
	if r.busy == "" {
		return busyCell{}
	}
	checks := sw(rowChecks(r, l.opts.Emoji))
	want := checks + min(checks, 1) + min(maxBusy, sw(r.busy))
	spare := max(0, c.room(width))
	if c.title > 0 {
		spare = max(0, c.title-minTitle)
	}
	take := min(max(0, want-c.badges), spare)
	cells := c.badges + take - checks
	gap := 0
	if checks > 0 && cells >= 2 {
		gap = 1
	}
	room := min(cells-gap, maxBusy)
	if room < 1 {
		return busyCell{}
	}
	if c.title == 0 {
		take = 0
	}
	return busyCell{verb: truncate(r.busy, room, "…"), gap: strings.Repeat(" ", gap), take: take}
}

// badgeCell is the session glyph and the badges of a row, the verb in the glyph's place when busy.
func (l *List) badgeCell(r row, busy busyCell, meta lipgloss.Style) string {
	head := paint(l.sty.session(r.session), sessionIcon(r.session, l.opts.Emoji))
	if busy.verb != "" {
		head = paint(l.sty.dim, busy.verb) + busy.gap
	}
	return head + paint(meta, rowChecks(r, l.opts.Emoji))
}
