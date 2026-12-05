// Package action chooses and renders the prompt for a PR row and plans the session steps that
// deliver it, as prr does. It does no I/O.
package action

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

var (
	ErrNothingToSend = errors.New("nothing to send")
	ErrSlashPrompt   = errors.New("a message starting with / does not run as a command through agent-manager send")
	ErrDashPrompt    = errors.New("a message starting with - would be read as an option by agent-manager")
	ErrLongPrompt    = errors.New("a message over the agent-manager byte limit is refused by send")
)

// MaxMessageBytes is agent-manager's limit on one sent message, measured after trimming white space.
const MaxMessageBytes = 8000

// Kind names a prompt: the keys of [prompts], except request_changes, which is a review body.
type Kind string

const (
	OwnResponse    Kind = "own_response"
	OthersNew      Kind = "others_new"
	OthersResponse Kind = "others_response"
	OwnApproved    Kind = "own_approved"
	OwnWaiting     Kind = "own_waiting"
	OthersApproved Kind = "others_approved"
	OthersWaiting  Kind = "others_waiting"
	Handled        Kind = "handled"
	requestChanges Kind = "request_changes"
)

var defaultPrompts = map[Kind]string{
	OwnResponse:    "this PR has a response, propose a response/fixes to their comments and review them with me",
	OthersNew:      "run a guided pr review on this pr, full scope, one at a time",
	OthersResponse: "there is a response on this PR, re-review it. First update the agent-manager diff to show only what changed since my last review, merges left out: take the commit of my last review as LAST, list `git rev-list --no-merges --reverse LAST..HEAD` on the PR head, and when the PR merged its base in since, make a throwaway branch from LAST in your worktree, cherry-pick those commits onto it (skip any that conflict and tell me which), and set the diff with the review tool: repo = that worktree, base = LAST, mode = branch. With no merge since LAST, set base = LAST on the PR branch itself.",
	OwnApproved:    "this PR is approved. check CI and merge readiness, and tell me what is left before it can merge",
	OwnWaiting:     "check where this PR stands, CI and merge readiness",
	OthersApproved: "this PR is already approved. summarize what it changes and anything I should still check before it merges",
	requestChanges: "Requesting changes, see my comments for details.",
}

const checkoutSentence = "The PR is not checked out in this worktree yet: run gh pr checkout {number} --detach first."

// PromptKind picks the prompt for a row, or "" for a state that has none. Approved is a state of
// both lists; only my own PRs carry HumanApproved there, so it tells the two apart.
func PromptKind(it classify.Item, mine bool) Kind {
	switch it.State {
	case classify.Handled:
		return Handled
	case classify.ReplyHuman, classify.ReplyBot:
		return OwnResponse
	case classify.Started, classify.NewDirect, classify.NewTeam, classify.NewSeen, classify.NotRequested:
		return OthersNew
	case classify.AwaitingHuman, classify.AwaitingBot, classify.AwaitingApproved:
		return OthersResponse
	case classify.WaitingOnAuthor:
		return OthersWaiting
	case classify.ApprovedInline:
		return OwnApproved
	case classify.Approved:
		if it.HumanApproved {
			return OwnApproved
		}
		return OthersApproved
	case classify.Replied, classify.Quiet:
		return OwnWaiting
	}
	return ""
}

// Prompt renders the text to send for the row: the repo's own prompt, else the global one, else the
// default; an empty value counts as unset. others_waiting and a handled PR of someone else fall back
// to others_response, my own handled PR to own_waiting.
func Prompt(cfg prconfig.Config, pr domain.PR, it classify.Item, mine bool) (string, error) {
	kind := PromptKind(it, mine)
	if kind == "" {
		return "", ErrNothingToSend
	}
	repo, ok := cfg.RepoByName(pr.Repo)
	if !ok {
		return "", fmt.Errorf("repo %q is not configured", pr.Repo)
	}
	return Render(withCheckout(template(cfg, repo, kind, mine)), pr), nil
}

// RequestChangesBody is the text of a request-changes review: no URL line and no checkout hint.
func RequestChangesBody(cfg prconfig.Config, pr domain.PR) string {
	repo, _ := cfg.RepoByName(pr.Repo)
	return RenderBody(template(cfg, repo, requestChanges, false), pr)
}

func template(cfg prconfig.Config, repo prconfig.Repo, kind Kind, mine bool) string {
	if s := repo.Prompts[string(kind)]; s != "" {
		return s
	}
	if s := cfg.Prompts[string(kind)]; s != "" {
		return s
	}
	if s := defaultPrompts[kind]; s != "" {
		return s
	}
	switch {
	case kind == OthersWaiting, kind == Handled && !mine:
		return template(cfg, repo, OthersResponse, mine)
	case kind == Handled:
		return template(cfg, repo, OwnWaiting, mine)
	}
	return ""
}

// withCheckout puts the checkout sentence on the line after the first {url}, prepending the URL line
// when the template has none, unless the template already tells the agent to check the PR out.
func withCheckout(tmpl string) string {
	if strings.Contains(tmpl, "gh pr checkout") {
		return tmpl
	}
	i := strings.Index(tmpl, "{url}")
	if i < 0 {
		return "{url}\n" + checkoutSentence + "\n\n" + tmpl
	}
	eol := strings.IndexByte(tmpl[i:], '\n')
	if eol < 0 {
		return tmpl + "\n" + checkoutSentence
	}
	eol += i
	return tmpl[:eol] + "\n" + checkoutSentence + tmpl[eol:]
}

// Render fills the placeholders and puts the PR URL on a first line when the template has no {url}.
func Render(template string, pr domain.PR) string {
	out := RenderBody(template, pr)
	if !strings.Contains(template, "{url}") {
		out = clean(pr.URL) + "\n\n" + out
	}
	return out
}

// RenderBody fills the placeholders and never adds the URL: the text goes on the PR itself. Control
// characters are stripped from every value, never from the template.
func RenderBody(template string, pr domain.PR) string {
	owner, name := "", pr.Repo
	if i := strings.LastIndex(pr.Repo, "/"); i >= 0 {
		owner, name = pr.Repo[:i], pr.Repo[i+1:]
	}
	return strings.NewReplacer(
		"{url}", clean(pr.URL),
		"{repo}", clean(name),
		"{owner}", clean(owner),
		"{number}", strconv.Itoa(pr.Number),
		"{title}", clean(pr.Title),
	).Replace(template)
}

// StartPrompt is the short prompt of a session started for a PR that has none: the PR's URL and the
// checkout sentence, with no template of the row's own.
func StartPrompt(pr domain.PR) string { return Render(withCheckout("{url}"), pr) }

// Clean drops the control and format characters of text that reaches a session as a prompt.
func Clean(s string) string { return clean(s) }

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
}

type StepKind int

const (
	EnsureGroup StepKind = iota
	Spawn
	Revive
	Restore
	Send
)

// Step is one action of a plan. EnsureGroup uses Group; Spawn uses Name, Group and Prompt; Revive and
// Restore use SessionID; Send uses SessionID and Prompt.
type Step struct {
	Kind      StepKind
	SessionID string
	Name      string
	Group     string
	Prompt    string
}

// Plan is what the card shows and then runs. Note is a status line to show when the plan opens.
type Plan struct {
	Steps   []Step
	Note    string
	Confirm string
}

// PlanFor delivers prompt to the PR's session whatever the row's state: a missing session is started
// (tag names it, group holds it), a live one gets a send, a dead or archived one is brought back first.
func PlanFor(res link.Resolution, tag, group string, prompt string) Plan {
	if res.State == list.SessionNone {
		return Plan{
			Steps: []Step{
				{Kind: EnsureGroup, Group: group},
				{Kind: Spawn, Name: tag, Group: group, Prompt: prompt},
			},
			Confirm: fmt.Sprintf("will start %s in %s", tag, group),
		}
	}
	id := res.SessionID
	name := res.Name
	if name == "" {
		name = id
	}
	send := Step{Kind: Send, SessionID: id, Prompt: prompt}
	switch res.State {
	case list.SessionDead:
		return Plan{
			Steps:   []Step{{Kind: Revive, SessionID: id}, send},
			Confirm: fmt.Sprintf("will revive %s, then send", name),
		}
	case list.SessionArchived:
		if res.Running {
			return Plan{
				Steps:   []Step{{Kind: Restore, SessionID: id}, send},
				Confirm: fmt.Sprintf("will restore %s, then send", name),
			}
		}
		return Plan{
			Steps:   []Step{{Kind: Restore, SessionID: id}, {Kind: Revive, SessionID: id}, send},
			Confirm: fmt.Sprintf("will restore and revive %s, then send", name),
		}
	}
	return Plan{Steps: []Step{send}, Confirm: "send to " + name}
}

// ValidatePrompt refuses text that agent-manager would run as a command or read as an option, and,
// for a send, one over its byte limit. A spawn prompt has no limit.
func ValidatePrompt(p string, forSend bool) error {
	switch t := strings.TrimLeft(p, " \t\r\n"); {
	case strings.HasPrefix(t, "/"):
		return ErrSlashPrompt
	case strings.HasPrefix(t, "-"):
		return ErrDashPrompt
	}
	if n := len(strings.TrimSpace(p)); forSend && n > MaxMessageBytes {
		return fmt.Errorf("%w: %d bytes, limit %d", ErrLongPrompt, n, MaxMessageBytes)
	}
	return nil
}
