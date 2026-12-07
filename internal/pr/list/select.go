package list

import "slices"

type SelectResult int

const (
	Selected SelectResult = iota
	Concealed
	Filtered
	Missing
)

// Select puts the cursor on the row with this key, in the tab shown first and else in the other,
// and says why it could not. Nothing moves unless the result is Selected, and neither the query
// nor h changes: the caller decides whether to clear or show them and asks again.
func (l *List) Select(key string) SelectResult {
	result := Missing
	for _, v := range [2]View{l.view, 1 - l.view} {
		i := slices.IndexFunc(l.rows[v], func(r row) bool { return r.key == key })
		if i < 0 {
			continue
		}
		r := l.rows[v][i]
		switch {
		case concealed(r) && !l.showHidden:
			if result == Missing {
				result = Concealed
			}
		case !l.matches(r):
			if result == Missing {
				result = Filtered
			}
		default:
			l.view = v
			l.cursor[v] = slices.IndexFunc(l.visible(v), func(r row) bool { return r.key == key })
			return Selected
		}
	}
	return result
}
