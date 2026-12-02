package classify

import (
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

type Rules struct {
	Login string
	Teams []string
	Bots  []string
	// ShowAll names the repos whose untouched PRs requested only from others still show.
	ShowAll map[string]bool
	// Handled is the PR's handled mark, zero when it has none.
	Handled func(domain.PR) Mark
}

// Mark is a handled mark: the PR's latest activity and its head commit when it was marked. Head is
// empty on a mark saved before heads were recorded.
type Mark struct {
	At   time.Time
	Head string
}

func (r Rules) mark(pr domain.PR) Mark {
	if r.Handled == nil {
		return Mark{}
	}
	return r.Handled(pr)
}

// moved reports a head that is no longer the one the mark recorded.
func (m Mark) moved(pr domain.PR) bool { return m.Head != "" && m.Head != pr.HeadOID }

// handled reports a PR with a mark, nothing newer than it and the head it was marked at. On that
// head a force push changed nothing, so only a mark without a head counts force pushes.
func (r Rules) handled(pr domain.PR) (time.Time, bool) {
	m := r.mark(pr)
	if m.At.IsZero() || m.moved(pr) {
		return m.At, false
	}
	return m.At, !latestActivity(pr, m.Head == "").After(m.At)
}

// LatestActivity is the newest submitted review, conversation comment, review-thread comment,
// non-merge commit or force push on the PR, by anyone; zero when it has none.
func LatestActivity(pr domain.PR) time.Time { return latestActivity(pr, true) }

func latestActivity(pr domain.PR, forcePushes bool) time.Time {
	var at time.Time
	later := func(t time.Time) {
		if t.After(at) {
			at = t
		}
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) {
			later(rv.At)
		}
	}
	for _, c := range pr.Comments {
		later(c.At)
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			later(c.At)
		}
	}
	for _, c := range NonMergeCommits(pr.Commits) {
		later(c.At)
	}
	if forcePushes {
		for _, fp := range pr.ForcePushes {
			later(fp)
		}
	}
	return at
}

func (r Rules) IsBot(a domain.Author) bool {
	if a.Type == "Bot" {
		return true
	}
	for _, b := range r.Bots {
		if strings.EqualFold(a.Login, b) {
			return true
		}
	}
	return false
}

func (r Rules) IsMe(a domain.Author) bool {
	return r.Login != "" && strings.EqualFold(a.Login, r.Login)
}

func NonMergeCommits(cs []domain.Commit) []domain.Commit {
	out := make([]domain.Commit, 0, len(cs))
	for _, c := range cs {
		if c.Parents <= 1 {
			out = append(out, c)
		}
	}
	return out
}
