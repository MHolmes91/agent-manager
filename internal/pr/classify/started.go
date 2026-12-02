package classify

import (
	"slices"
	"sort"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

// PromoteStarted moves untouched NEW and NOT REQUESTED items whose PR has a linked session to Started. session
// reports whether the PR has a link and whether that session is live. It returns a new slice
// and leaves items as they were, so callers can keep the unpromoted classification.
func PromoteStarted(items []Item, session func(domain.PR) (linked, live bool)) []Item {
	out := slices.Clone(items)
	for i, it := range out {
		switch it.State {
		case NewDirect, NewTeam, NewSeen, NotRequested:
		default:
			continue
		}
		if linked, live := session(it.PR); linked {
			out[i].State, out[i].Rank, out[i].SessionLive = Started, othersRank[Started], live
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return lessOthers(out[i], out[j]) })
	return out
}
