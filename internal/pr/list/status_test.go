package list

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

func queuedData(r row) Data {
	return Data{Own: []classify.Item{item(classify.Quiet, pr(3701, "Not queued", "me")), r.item}}
}

func TestStatusQueuedRowShowsPosition(t *testing.T) {
	l := newList(queuedData(queuedRow("SUCCESS", "AWAITING_CHECKS", "PENDING", 2)), Options{})
	press(l, "2")
	if got := l.Status(); got != "" {
		t.Errorf("status %q on a row that is not queued", got)
	}
	press(l, "j")
	if got, want := l.Status(), "queued #2 of acme/web: awaiting checks"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
	press(l, "k")
	if got := l.Status(); got != "" {
		t.Errorf("status %q after moving off the queued row", got)
	}
}

func TestStatusQueuedRowStates(t *testing.T) {
	for _, c := range []struct {
		state string
		pos   int
		want  string
	}{
		{"QUEUED", 1, "queued #1 of acme/web: queued"},
		{"MERGEABLE", 1, "queued #1 of acme/web: mergeable"},
		{"UNMERGEABLE", 4, "queued #4 of acme/web: unmergeable"},
		{"LOCKED", 4, "queued #4 of acme/web: locked"},
		{"AWAITING_CHECKS", 3, "queued #3 of acme/web: awaiting checks"},
		{"", 0, "queued in acme/web"},
	} {
		l := newList(queuedData(queuedRow("SUCCESS", c.state, "", c.pos)), Options{})
		press(l, "2", "j")
		if got := l.Status(); got != c.want {
			t.Errorf("state %q: status %q, want %q", c.state, got, c.want)
		}
	}
}

func TestStatusShowsTheHandledMark(t *testing.T) {
	l := newList(Data{Others: []classify.Item{handledRow()}}, Options{})
	press(l, "h")
	if got, want := l.Status(), "handled "+handledAt.Local().Format(handledLayout); got != want {
		t.Errorf("status %q, want %q", got, want)
	}
	if got := rowStatus(item(classify.Handled, pr(1, "t", "a"))); got != "" {
		t.Errorf("a handled row without a time has status %q", got)
	}
	both := handledRow()
	both.PR.InMergeQueue = true
	if got, want := rowStatus(both), "handled "+handledAt.Local().Format(handledLayout)+"; queued in acme/web"; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
}
