// Package view maps classified pull requests onto the rows of the session rail.
package view

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/ui/rail"
)

type Mode int

const (
	Others Mode = iota
	Own
)

// SessionState is the session linked to a PR; the zero value means none.
type SessionState struct{ ID, Status string }

type Options struct {
	Mode      Mode
	ShowQuiet bool
	Emoji     bool
}

type Rows struct {
	Snapshot rail.Snapshot
	ByKey    map[string]classify.Item
}

func Key(pr domain.PR) string { return fmt.Sprintf("pr:%s#%d", pr.Repo, pr.Number) }

var stateNames = map[classify.State]string{
	classify.AwaitingHuman:    "AWAITING (human)",
	classify.AwaitingBot:      "AWAITING (bot)",
	classify.AwaitingApproved: "AWAITING (approved)",
	classify.Started:          "STARTED",
	classify.NewDirect:        "NEW (direct)",
	classify.NewTeam:          "NEW (team or no requests)",
	classify.NewSeen:          "NEW (seen)",
	classify.NotRequested:     "NOT REQUESTED",
	classify.ReplyHuman:       "REPLY (human)",
	classify.ReplyBot:         "REPLY (bot)",
	classify.ApprovedInline:   "APPROVED WITH INLINE COMMENTS",
	classify.Approved:         "APPROVED",
	classify.Replied:          "REPLIED",
	classify.Quiet:            "QUIET",
	classify.WaitingOnAuthor:  "WAITING ON AUTHOR",
	classify.Handled:          "HANDLED",
}

type glyph struct{ emoji, ascii string }

func (g glyph) pick(emoji bool) string {
	if emoji {
		return g.emoji
	}
	return g.ascii
}

var (
	glyphLive    = glyph{"🔧", "w"}
	glyphWaiting = glyph{"✋", "h"}
	glyphIdle    = glyph{"💤", "z"}
	glyphDead    = glyph{"🪦", "x"}

	glyphBot       = glyph{"🤖", "B"}
	glyphDraft     = glyph{"📝", "D"}
	glyphApproved  = glyph{"✅", "A"}
	glyphChanges   = glyph{"❌", "X"}
	glyphCommented = glyph{"💭", "C"}
	glyphChecksOK  = glyph{"🟢", "+"}
	glyphChecksBad = glyph{"🔴", "F"}
	glyphChecksRun = glyph{"🟡", "~"}
	glyphQueue     = glyph{"📦", "Q"}
)

// sessionGlyph reads the store's session statuses the way prr reads a manager session's.
func sessionGlyph(status string) glyph {
	switch status {
	case "dead":
		return glyphDead
	case "waiting", "errored":
		return glyphWaiting
	case "idle", "finished":
		return glyphIdle
	}
	return glyphLive
}

func badges(it classify.Item, emoji bool) string {
	var out strings.Builder
	add := func(g glyph) { out.WriteString(g.pick(emoji)) }
	if it.BotAuthored {
		add(glyphBot)
	}
	if it.PR.IsDraft {
		add(glyphDraft)
	}
	switch it.MyReview {
	case "APPROVED":
		add(glyphApproved)
	case "CHANGES_REQUESTED":
		add(glyphChanges)
	case "COMMENTED":
		add(glyphCommented)
	}
	p := it.PR
	if p.InMergeQueue {
		add(glyphQueue)
		switch domain.QueueCI(p) {
		case "success":
			add(glyphChecksOK)
		case "pending":
			add(glyphChecksRun)
		default:
			add(glyphChecksBad)
		}
		return out.String()
	}
	switch p.ChecksState {
	case "SUCCESS":
		if p.ChecksWaiting() {
			add(glyphChecksRun)
		} else {
			add(glyphChecksOK)
		}
	case "FAILURE", "ERROR":
		add(glyphChecksBad)
	case "PENDING", "EXPECTED":
		add(glyphChecksRun)
	}
	return out.String()
}

func railStatus(s classify.State) string {
	switch s {
	case classify.AwaitingHuman, classify.AwaitingBot, classify.AwaitingApproved,
		classify.ReplyHuman, classify.ReplyBot,
		classify.NewDirect, classify.NewTeam, classify.NewSeen, classify.Started:
		return "waiting"
	case classify.Approved, classify.ApprovedInline:
		return "finished"
	}
	return ""
}

func paneLine(opts Options, it classify.Item, linked SessionState, has bool) string {
	var head string
	if has {
		head = sessionGlyph(linked.Status).pick(opts.Emoji)
	}
	parts := []string{head + badges(it, opts.Emoji), it.PR.Author.Login}
	if opts.Mode == Others && (it.PR.Additions != 0 || it.PR.Deletions != 0) {
		parts = append(parts, "+"+strconv.Itoa(it.PR.Additions)+"/-"+strconv.Itoa(it.PR.Deletions))
	}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " ")
}

func shortRepo(repo string) string {
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		return repo[i+1:]
	}
	return repo
}

func quiet(s classify.State) bool { return s == classify.WaitingOnAuthor || s == classify.Handled }

func Build(opts Options, items []classify.Item, sessions map[string]SessionState, _ time.Time) Rows {
	if opts.Mode == Others {
		items = classify.PromoteStarted(items, func(pr domain.PR) (bool, bool) {
			s, ok := sessions[Key(pr)]
			live := ok && s.Status != "dead"
			return live, live
		})
	}
	kept := make([]classify.Item, 0, len(items))
	for _, it := range items {
		if opts.ShowQuiet || !quiet(it.State) {
			kept = append(kept, it)
		}
	}

	var order []classify.State
	rank := map[classify.State]int{}
	count := map[classify.State]int{}
	for _, it := range kept {
		if _, seen := count[it.State]; !seen {
			order = append(order, it.State)
			rank[it.State] = it.Rank
		}
		count[it.State]++
	}
	slices.SortStableFunc(order, func(a, b classify.State) int { return rank[a] - rank[b] })
	group := map[classify.State]string{}
	rows := Rows{ByKey: make(map[string]classify.Item, len(kept))}
	for _, st := range order {
		group[st] = fmt.Sprintf("%s (%d)", stateNames[st], count[st])
		rows.Snapshot.Groups = append(rows.Snapshot.Groups, group[st])
	}

	for _, it := range kept {
		key := Key(it.PR)
		linked, has := sessions[key]
		rows.ByKey[key] = it
		rows.Snapshot.Sessions = append(rows.Snapshot.Sessions, rail.Session{
			ID:           key,
			Name:         fmt.Sprintf("#%d %s", it.PR.Number, it.PR.Title),
			Tool:         shortRepo(it.PR.Repo),
			Group:        group[it.State],
			Status:       railStatus(it.State),
			LastStatusAt: it.PR.UpdatedAt,
			PaneLine:     paneLine(opts, it, linked, has),
		})
	}
	return rows
}
