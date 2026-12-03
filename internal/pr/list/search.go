package list

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const maxQuery = 200

func (l *List) Searching() bool { return l.searching }

func (l *List) Query() string { return l.query }

// Paste appends text to the query while typing, as the typed keys would.
func (l *List) Paste(text string) Action {
	if !l.searching || !l.typeText(text) {
		return Action{}
	}
	return Action{Intent: Redraw}
}

func (l *List) startSearch() {
	l.searching = true
	l.setQuery("")
}

func (l *List) clearQuery() {
	l.searching = false
	l.setQuery("")
}

// setQuery puts both views' cursors back on their first row, as prr does on every edit.
func (l *List) setQuery(q string) {
	l.query, l.needle = q, strings.ToLower(q)
	l.cursor, l.top = [2]int{}, [2]int{}
}

// searchKey takes every key while typing: text, backspace, enter and esc. Anything else is ignored,
// so a letter bound elsewhere stays a letter.
func (l *List) searchKey(k string) Action {
	switch k {
	case "enter":
		l.searching = false
	case "esc":
		l.clearQuery()
	case "backspace":
		rs := []rune(l.query)
		if len(rs) == 0 {
			return Action{}
		}
		l.setQuery(string(rs[:len(rs)-1]))
	case "space":
		return l.typed(" ")
	default:
		if utf8.RuneCountInString(k) != 1 {
			return Action{}
		}
		return l.typed(k)
	}
	return Action{Intent: Redraw}
}

func (l *List) typed(text string) Action {
	if !l.typeText(text) {
		return Action{}
	}
	return Action{Intent: Redraw}
}

// typeText appends text flattened to one clean line, up to maxQuery runes, and reports whether the
// query grew.
func (l *List) typeText(text string) bool {
	room := maxQuery - utf8.RuneCountInString(l.query)
	rs := []rune(OneLine(text))
	if room <= 0 || len(rs) == 0 {
		return false
	}
	l.setQuery(l.query + string(rs[:min(room, len(rs))]))
	return true
}

func (l *List) matches(r row) bool {
	if l.needle == "" {
		return true
	}
	pr := r.item.PR
	for _, s := range []string{"#" + strconv.Itoa(pr.Number), r.key, pr.Title, pr.Author.Login, pr.Repo} {
		if strings.Contains(strings.ToLower(s), l.needle) {
			return true
		}
	}
	return false
}

// typingLines is the one line that replaces the status while typing: the query behind a slash, its
// tail kept when it is wider than the line, and a cell left for the caret.
func (l *List) typingLines(width, limit int) []Line {
	if limit < 1 {
		return nil
	}
	text := "/" + tail(l.query, max(width-2, 0))
	return []Line{{Text: truncate(paint(l.sty.name, text), width, "") + l.opts.CursorMarker}}
}

// tail is the last cells of s that fit in w, behind an ellipsis when it cut.
func tail(s string, w int) string {
	if sw(s) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	out := ansi.TruncateLeft(s, sw(s)-(w-1), "…")
	for cut := sw(s) - (w - 1) + 1; sw(out) > w && cut <= sw(s); cut++ {
		out = ansi.TruncateLeft(s, cut, "…")
	}
	return out
}
