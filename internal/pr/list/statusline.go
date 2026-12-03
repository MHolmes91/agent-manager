package list

import (
	"strings"
	"unicode/utf8"
)

// maxStatusLines is how many wrapped lines the status and the clock may take at the bottom.
const maxStatusLines = 2

// SetStatus sets the transient status line; the next key clears it.
func (l *List) SetStatus(text string) { l.status = OneLine(text) }

// SetClock sets the face shown before the status line, "" hides it.
func (l *List) SetClock(face string) { l.clock = strings.TrimSpace(OneLine(face)) }

// statusLines is the transient status and the clock face that Lines reserves room for, nil when
// there is neither. The selected row's own status never reserves: see rowStatusLines.
func (l *List) statusLines(width, limit int) []Line {
	if l.searching {
		return l.typingLines(width, limit)
	}
	text := strings.TrimSpace(l.status)
	if l.query != "" {
		text = strings.TrimSpace("/" + l.query + "  " + text)
	}
	return l.wrapStatus(text, truncate(l.clock, width, "…"), width, limit)
}

// rowStatusLines is the selected row's own status, for the lines a short body leaves free. It
// takes no room from the body, so selecting a row never moves the rows.
func (l *List) rowStatusLines(width, limit int) []Line {
	if l.status != "" || l.clock != "" || l.query != "" {
		return nil
	}
	r, ok := l.selectedRow()
	if !ok {
		return nil
	}
	return l.wrapStatus(strings.TrimSpace(OneLine(rowStatus(r.item))), "", width, limit)
}

// wrapStatus wraps text behind the face to the width and cuts it to at most limit lines; the
// last one ends with an ellipsis when text was cut.
func (l *List) wrapStatus(text, face string, width, limit int) []Line {
	limit = min(limit, maxStatusLines)
	if limit < 1 || (text == "" && face == "") {
		return nil
	}
	first := width
	if face != "" {
		first = width - sw(face) - 1
	}
	var rows []string
	if text == "" {
		rows = []string{""}
	} else {
		rows = wrapWords(text, first, width)
	}
	if len(rows) > limit {
		rows[limit-1] = truncate(strings.Join(rows[limit-1:], " "), width, "…")
		rows = rows[:limit]
	}
	st := l.sty.name
	if strings.HasPrefix(text, "error:") {
		st = l.sty.errored
	}
	out := make([]Line, len(rows))
	for i, r := range rows {
		line := paint(st, r)
		if i == 0 && face != "" {
			line = paint(l.sty.accent, face)
			if r != "" {
				line += " " + paint(st, r)
			}
		}
		out[i] = Line{Text: truncate(line, width, "")}
	}
	return out
}

// wrapWords breaks s at spaces into lines of width cells, the first of first cells; a word wider
// than a line is cut. A first line too narrow for the first word is left empty.
func wrapWords(s string, first, width int) []string {
	var lines []string
	cur, avail := "", first
	flush := func() {
		lines = append(lines, cur)
		cur, avail = "", width
	}
	for _, w := range strings.Fields(s) {
		for w != "" {
			switch {
			case cur == "" && sw(w) <= avail:
				cur, w = w, ""
			case cur != "" && sw(cur)+1+sw(w) <= avail:
				cur, w = cur+" "+w, ""
			case cur != "" || sw(w) <= width || avail < width:
				flush()
			default:
				head := truncate(w, width, "")
				if head == "" {
					// Not even one grapheme fits: drop a rune so the loop ends.
					_, n := utf8.DecodeRuneInString(w)
					w = w[n:]
					continue
				}
				lines = append(lines, head)
				w = w[len(head):]
			}
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// Transient is the status a key or the root set, without the selected row's own fallback.
func (l *List) Transient() string { return l.status }
