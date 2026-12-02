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
	// finish pads so the status lines end the window.
	finish := func() []Line {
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
		out = append(out, Line{Text: paint(l.sty.dim, truncate(emptyView, width, "…"))})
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
	if c.title > 0 {
		rest = append(rest, paint(name, fit(OneLine(pr.Title), c.title)))
	}
	if c.author > 0 {
		rest = append(rest, paint(meta, fit(OneLine(pr.Author.Login), c.author)))
	}
	if c.badges > 0 {
		rest = append(rest, l.badgeCell(r, c.badges, meta))
	}
	b.WriteString(strings.Join(rest, " "))
	return truncate(b.String(), width, "")
}

// badgeCell is the session glyph and the badges of a row; a busy verb takes the glyph's place,
// cut to what the column leaves it.
func (l *List) badgeCell(r row, w int, meta lipgloss.Style) string {
	checks := rowChecks(r, l.opts.Emoji)
	head := paint(l.sty.session(r.session), sessionIcon(r.session, l.opts.Emoji))
	gap := ""
	if r.busy != "" {
		if checks != "" {
			gap = " "
		}
		if room := min(w-sw(checks)-len(gap), maxBusy); room >= 1 {
			head = paint(l.sty.dim, truncate(r.busy, room, "…"))
		} else {
			gap = ""
		}
	}
	return head + gap + paint(meta, checks)
}
