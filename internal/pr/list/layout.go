package list

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	minTitle  = 8
	maxAuthor = 14
	minRepo   = 4
	minAuthor = 4
	// minSizePane is the narrowest pane that shows the size column.
	minSizePane = 50
	// minIconPane is the narrowest pane that shows the state icon column: below it the group
	// header already says the state.
	minIconPane = 40
	// maxBusy is the widest a busy verb is shown before an ellipsis.
	maxBusy = 10
)

// floor is the narrowest the badges column may be squeezed to, which a busy verb is cut to.
type columns struct{ icon, repo, num, size, title, author, badges, floor int }

func sw(s string) int { return ansi.StringWidth(s) }

// layout allots the cells of a row. The marker, the number and the badges are reserved first;
// the title takes what remains. When the title would be under minTitle, the size gives way, then
// the author, then the repo prefix, then the state icon column.
func layout(width int, rows []row, emoji bool, repos int, withSize bool) columns {
	c := columns{repo: -1}
	repoW := 0
	for _, r := range rows {
		pr := r.item.PR
		c.num = max(c.num, 1+len(strconv.Itoa(pr.Number)))
		c.author = max(c.author, min(maxAuthor, sw(OneLine(pr.Author.Login))))
		base := sw(rowBadges(r, emoji))
		want, floor := base, base
		if r.busy != "" {
			checks := sw(rowChecks(r, emoji))
			gap := min(checks, 1)
			want = max(base, checks+gap+min(maxBusy, sw(r.busy)))
			floor = max(base, checks+gap+1)
		}
		c.badges, c.floor = max(c.badges, want), max(c.floor, floor)
		repoW = max(repoW, sw(OneLine(repoShort(pr.Repo))))
		if withSize && width >= minSizePane {
			c.size = max(c.size, sw(sizeText(r)))
		}
	}
	if repos > 1 {
		c.repo = repoW
	}
	if width >= minIconPane {
		c.icon = stateColumnWidth(emoji)
	}

	c.squeeze(width)
	if over := -c.room(width); over > 0 && c.badges > c.floor {
		c.badges = max(c.floor, c.badges-over)
	}
	return c
}

// squeeze drops columns until the title has minTitle cells: the size first, then the author, then
// the repo prefix, then the state icon. The title then takes what remains, and is left out when
// that is still under minTitle.
func (c *columns) squeeze(width int) {
	if c.room(width) < minTitle {
		c.size = 0
	}
	if short := minTitle - c.room(width); short > 0 {
		c.author = max(0, c.author-short)
		if c.author < minAuthor {
			c.author = 0
		}
	}
	if short := minTitle - c.room(width); short > 0 && c.repo >= 0 {
		if c.repo > minRepo {
			c.repo = max(minRepo, c.repo-short)
		}
		if c.room(width) < minTitle {
			c.repo = -1
		}
	}
	if c.room(width) < minTitle {
		c.icon = 0
	}
	if c.title = c.room(width); c.title < minTitle {
		c.title = 0
	}
}

// prefix is the marker, state icon, repo, number and the gap after them.
func (c columns) prefix() int {
	n := 1 + c.num + 1 + max(c.repo, 0)
	if c.icon > 0 {
		n += c.icon + 1
	}
	if c.size > 0 {
		n += c.size + 1
	}
	return n
}

// room is what the title gets: the width less the prefix and the columns after the title, each
// behind a one cell gap.
func (c columns) room(width int) int {
	n := c.prefix()
	if c.author > 0 {
		n += 1 + c.author
	}
	if c.badges > 0 {
		n += 1 + c.badges
	}
	return width - n
}

func repoShort(repo string) string {
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		return repo[i+1:]
	}
	return repo
}

// busyVerb is a busy verb as a row shows it, "" when there is none.
func busyVerb(s string) string { return strings.TrimSpace(OneLine(s)) }

func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-sw(s)))
}

// truncate cuts s to w cells as ansi.StringWidth, which the root's painter uses, measures them.
// ansi.Truncate counts a grapheme with an ASCII base such as the keycap 1️⃣ as one cell where
// StringWidth counts two, so the cut can come out a cell too wide; cut again until it fits.
func truncate(s string, w int, tail string) string {
	out := ansi.Truncate(s, w, tail)
	for cut := w - 1; sw(out) > w && cut >= 0; cut-- {
		out = ansi.Truncate(s, cut, tail)
	}
	if sw(out) > w {
		return ""
	}
	return out
}

// formatSize is "+adds/-dels", a count above 9999 cut to thousands ("12k"); empty when both are 0.
func formatSize(adds, dels int) string {
	if adds <= 0 && dels <= 0 {
		return ""
	}
	count := func(n int) string {
		n = max(n, 0)
		if n > 9999 {
			return strconv.Itoa(n/1000) + "k"
		}
		return strconv.Itoa(n)
	}
	return "+" + count(adds) + "/-" + count(dels)
}

func sizeText(r row) string { return formatSize(r.item.PR.Additions, r.item.PR.Deletions) }

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}

// OneLine makes a string from GitHub inert on one line: no escape sequence, control character or
// bidi override reaches the terminal, and line breaks and tabs become spaces.
func OneLine(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
}
