package list

import "time"

const doubleClick = 400 * time.Millisecond

// RowAt maps a line of the last Lines result to its row; headers, banners and the tab line map
// to none.
func (l *List) RowAt(y int) (key string, ok bool) {
	if y < 0 || y >= len(l.lineKeys) || l.lineKeys[y] == "" {
		return "", false
	}
	return l.lineKeys[y], true
}

// Click takes x and y relative to the first line of the last Lines result. A second click on
// the same row within the double click window opens it.
func (l *List) Click(x, y int, now time.Time) Action {
	if len(l.lineKeys) == 0 {
		l.lastKey = ""
		return Action{}
	}
	if y == 0 {
		l.lastKey = ""
		v := Others
		if x >= l.tabSplit {
			v = Own
		}
		if v == l.view {
			return Action{}
		}
		l.view = v
		return Action{Intent: Redraw}
	}
	key, ok := l.RowAt(y)
	if !ok {
		l.lastKey = ""
		return Action{}
	}
	if key == l.lastKey && now.Sub(l.lastClick) <= doubleClick {
		l.lastKey = ""
		return Action{Intent: Open, Key: key}
	}
	l.lastKey, l.lastClick = key, now
	for i, r := range l.visible(l.view) {
		if r.key == key {
			l.cursor[l.view] = i
			break
		}
	}
	return Action{Intent: Redraw}
}

// Wheel moves the cursor by step rows without wrapping.
func (l *List) Wheel(step int) Action {
	cur := l.cursor[l.view]
	l.cursor[l.view] = clamp(cur+step, len(l.visible(l.view)))
	if l.cursor[l.view] == cur {
		return Action{}
	}
	return Action{Intent: Redraw}
}
