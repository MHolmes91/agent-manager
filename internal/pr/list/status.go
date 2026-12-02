package list

import (
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

const handledLayout = "2006-01-02 15:04"

// rowStatus is the status line of the selected row when nothing else is shown: when it was marked
// handled, then its merge queue place.
func rowStatus(it classify.Item) string {
	var parts []string
	if it.State == classify.Handled && !it.HandledAt.IsZero() {
		parts = append(parts, "handled "+it.HandledAt.Local().Format(handledLayout))
	}
	if q := queueStatus(it.PR); q != "" {
		parts = append(parts, q)
	}
	return strings.Join(parts, "; ")
}

// queueStatus is the status line for a row in the merge queue, "" for any other row.
func queueStatus(p domain.PR) string {
	if !p.InMergeQueue {
		return ""
	}
	out := "queued in " + p.Repo
	if p.QueuePosition > 0 {
		out = "queued #" + strconv.Itoa(p.QueuePosition) + " of " + p.Repo
	}
	if p.QueueState != "" {
		out += ": " + strings.ToLower(strings.ReplaceAll(p.QueueState, "_", " "))
	}
	return out
}
