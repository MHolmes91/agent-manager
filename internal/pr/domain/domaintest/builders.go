package domaintest

import (
	"fmt"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

type Opt func(*domain.PR)

func PR(repo string, n int, opts ...Opt) domain.PR {
	pr := domain.PR{
		Repo:   repo,
		Number: n,
		ID:     fmt.Sprintf("PR_%s#%d", repo, n),
		Title:  fmt.Sprintf("PR %d", n),
		URL:    fmt.Sprintf("https://github.com/%s/pull/%d", repo, n),
		Author: domain.Author{Login: "author", Type: "User"},
	}
	for _, o := range opts {
		o(&pr)
	}
	return pr
}

func Author(login, typ string) Opt {
	return func(p *domain.PR) { p.Author = domain.Author{Login: login, Type: typ} }
}

func Draft() Opt {
	return func(p *domain.PR) { p.IsDraft = true }
}

func RequestUser(login string) Opt {
	return func(p *domain.PR) { p.Requests = append(p.Requests, domain.Request{User: login}) }
}

func RequestTeam(org, slug string) Opt {
	return func(p *domain.PR) {
		p.Requests = append(p.Requests, domain.Request{TeamOrg: org, TeamSlug: slug})
	}
}

func ReviewBy(login, typ, state string, at time.Time, oid, body string) Opt {
	return func(p *domain.PR) {
		p.Reviews = append(p.Reviews, domain.Review{
			Author:    domain.Author{Login: login, Type: typ},
			State:     state,
			At:        at,
			CommitOID: oid,
			Body:      body,
		})
	}
}

func IssueCommentBy(login, typ string, at time.Time) Opt {
	return func(p *domain.PR) { p.Comments = append(p.Comments, CommentBy(login, typ, at)) }
}

func CommentBy(login, typ string, at time.Time) domain.Comment {
	return domain.Comment{Author: domain.Author{Login: login, Type: typ}, At: at}
}

func ThreadBy(resolved, outdated bool, comments ...domain.Comment) Opt {
	return func(p *domain.PR) {
		p.Threads = append(p.Threads, domain.Thread{Resolved: resolved, Outdated: outdated, Comments: comments})
	}
}

func CommitAt(oid string, at time.Time, parents int) Opt {
	return func(p *domain.PR) {
		p.Commits = append(p.Commits, domain.Commit{OID: oid, At: at, Parents: parents})
	}
}

func Head(oid string) Opt {
	return func(p *domain.PR) { p.HeadOID = oid }
}

func ForcePushAt(at time.Time) Opt {
	return func(p *domain.PR) { p.ForcePushes = append(p.ForcePushes, at) }
}

func CreatedAt(at time.Time) Opt {
	return func(p *domain.PR) { p.CreatedAt = at }
}

func ReviewInline(login, typ, state string, at time.Time, oid, body string, inline int) Opt {
	return func(p *domain.PR) {
		ReviewBy(login, typ, state, at, oid, body)(p)
		p.Reviews[len(p.Reviews)-1].InlineComments = inline
	}
}

func CheckRun(name, conclusion string, runID int64) Opt {
	return func(p *domain.PR) {
		p.Checks = append(p.Checks, domain.Check{Name: name, Kind: domain.CheckRun, Conclusion: conclusion, RunID: runID})
	}
}

func StatusContext(name, state string) Opt {
	return func(p *domain.PR) {
		p.Checks = append(p.Checks, domain.Check{Name: name, Kind: domain.StatusContext, Conclusion: state})
	}
}
