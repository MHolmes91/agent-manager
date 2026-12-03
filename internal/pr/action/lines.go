package action

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
)

// NoReviewers is what R says when nobody who reviewed can be asked again.
const NoReviewers = "no reviewers to re-request"

func prRef(pr domain.PR) string { return list.OneLine(pr.Repo) + "#" + strconv.Itoa(pr.Number) }

func sha7(sha string) string {
	sha = list.OneLine(sha)
	if len(sha) > 7 {
		sha = sha[:7]
	}
	if sha == "" {
		sha = "unknown head"
	}
	return sha
}

func words(s string) string { return list.OneLine(strings.ReplaceAll(strings.ToLower(s), "_", " ")) }

func ApproveLine(it classify.Item) string {
	return fmt.Sprintf("approve %s at %s? (%d new commits since your review)", prRef(it.PR), sha7(it.PR.HeadOID), it.NewCommits)
}

func RequestChangesLine(pr domain.PR) string { return "request changes on " + prRef(pr) + "?" }

// CloseLine names the author even on my own PR, so the line reads the same in both views.
func CloseLine(pr domain.PR) string {
	return fmt.Sprintf("close %s \"%s\" by %s? It can be reopened.", prRef(pr), list.OneLine(pr.Title), list.OneLine(pr.Author.Login))
}

// ReRequestLine names each target as the re-request sends it: a Bot account with its [bot] suffix.
func ReRequestLine(pr domain.PR, targets []classify.Reviewer, mode classify.ReReviewMode) string {
	if len(targets) == 0 {
		switch mode {
		case classify.ReReviewHumans:
			return "no humans to re-request (b changes mode)"
		case classify.ReReviewBots:
			return "no bots to re-request (b changes mode)"
		}
		return NoReviewers
	}
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, list.OneLine(t.SentLogin()))
	}
	return fmt.Sprintf("re-request review (%s) from: %s on %s", mode, strings.Join(names, ", "), prRef(pr))
}

func RerunLine(pr domain.PR) string {
	p := domain.PlanRerunFailed(pr.Checks)
	line := fmt.Sprintf("Re-run CI: %d workflow runs (%d failed or cancelled checks) on %s at %s?",
		len(p.Runs), p.Failed, prRef(pr), sha7(pr.HeadOID))
	if len(p.NotRerunnable) > 0 {
		names := make([]string, len(p.NotRerunnable))
		for i, n := range p.NotRerunnable {
			names[i] = list.OneLine(n)
		}
		line += "; not re-runnable: " + strings.Join(names, ", ")
	}
	return line
}

// MergeLine prints the head the merge will be pinned to, which prr's line leaves out. mine is
// whether I wrote the PR: the line names the author only on someone else's.
func MergeLine(pr domain.PR, plan github.MergePlan, mine bool) string {
	var how string
	switch {
	case plan.Queue && plan.Auto:
		how = "enable auto-merge via the merge queue"
	case plan.Queue:
		how = "add to merge queue"
	case plan.Auto:
		how = "enable auto-merge, " + list.OneLine(plan.Method)
	default:
		how = list.OneLine(plan.Method)
	}
	mode := "default"
	if plan.Auto {
		mode = "auto"
	}
	checks := "no checks"
	if pr.ChecksState != "" {
		checks = "checks " + words(pr.ChecksState)
		if pr.ChecksWaiting() {
			checks += " but blocked"
		}
	}
	if pr.InMergeQueue {
		checks = "queue checks " + domain.QueueCI(pr)
	}
	review := "none"
	switch pr.ReviewDecision {
	case "":
	case "REVIEW_REQUIRED":
		review = "required"
	default:
		review = words(pr.ReviewDecision)
	}
	who := ""
	if !mine {
		who = "by " + list.OneLine(pr.Author.Login) + " "
	}
	line := fmt.Sprintf("merge %s at %s %sinto %s: %s, mode %s? %s, review %s, %s",
		prRef(pr), sha7(pr.HeadOID), who, list.OneLine(pr.BaseRef), how, mode, checks, review, mergeStatus(pr))
	if failed := domain.FailedChecks(pr); len(failed) > 0 {
		n := 0
		for _, c := range failed {
			if c.Rerunnable() {
				n++
			}
		}
		what := "checks"
		if pr.InMergeQueue {
			what = "head checks"
		}
		line += fmt.Sprintf(", %d %s failed or cancelled (%d re-runnable)", len(failed), what, n)
	}
	return line
}

func mergeStatus(pr domain.PR) string {
	switch s := pr.MergeStateStatus; s {
	case "", "UNKNOWN":
		return "checking"
	case "BLOCKED", "BEHIND", "DIRTY":
		return "warning: " + words(s)
	default:
		return words(s)
	}
}
