package action

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

func testPR() domain.PR {
	pr := domaintest.PR("acme/web", 42)
	pr.URL = "https://github.com/acme/web/pull/42"
	pr.Title = "Fix the thing"
	return pr
}

func cfgWith(global map[string]string, repo map[string]string) prconfig.Config {
	return prconfig.Config{
		Repos:   []prconfig.Repo{{Name: "acme/web", Path: "/src/web", Prompts: repo}},
		Prompts: global,
	}
}

func TestPromptKindTableMatchesPrr(t *testing.T) {
	cases := []struct {
		state    classify.State
		mine     bool
		approved bool
		want     Kind
	}{
		{classify.Handled, true, false, "handled"},
		{classify.Handled, false, false, "handled"},
		{classify.ReplyHuman, true, false, "own_response"},
		{classify.ReplyBot, true, false, "own_response"},
		{classify.Started, false, false, "others_new"},
		{classify.NewDirect, false, false, "others_new"},
		{classify.NewTeam, false, false, "others_new"},
		{classify.NewSeen, false, false, "others_new"},
		{classify.NotRequested, false, false, "others_new"},
		{classify.AwaitingHuman, false, false, "others_response"},
		{classify.AwaitingBot, false, false, "others_response"},
		{classify.AwaitingApproved, false, false, "others_response"},
		{classify.WaitingOnAuthor, false, false, "others_waiting"},
		{classify.ApprovedInline, true, false, "own_approved"},
		{classify.Approved, true, true, "own_approved"},
		{classify.Approved, false, false, "others_approved"},
		{classify.Replied, true, false, "own_waiting"},
		{classify.Quiet, true, false, "own_waiting"},
		{classify.State("bogus"), false, false, ""},
	}
	for _, c := range cases {
		got := PromptKind(classify.Item{State: c.state, HumanApproved: c.approved}, c.mine)
		if got != c.want {
			t.Errorf("%s mine=%v approved=%v: got %q, want %q", c.state, c.mine, c.approved, got, c.want)
		}
	}
	for _, s := range classify.States() {
		if PromptKind(classify.Item{State: s}, false) == "" && PromptKind(classify.Item{State: s}, true) == "" {
			t.Errorf("state %s has no prompt kind in either view", s)
		}
	}
}

func TestRenderSubstitutesAndPrependsTheURL(t *testing.T) {
	pr := testPR()
	got := Render("review {owner}/{repo}#{number}: {title}", pr)
	want := "https://github.com/acme/web/pull/42\n\nreview acme/web#42: Fix the thing"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = Render("see {url} now\nsecond line", pr)
	if want := "see https://github.com/acme/web/pull/42 now\nsecond line"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderStripsControlCharactersFromTitle(t *testing.T) {
	pr := testPR()
	pr.Title = "a\nb\x1b[31mc\x00\td\u0085e\x7ff"
	got := Render("T: {title}\nnext\tline", pr)
	if want := "https://github.com/acme/web/pull/42\n\nT: ab[31mcdef\nnext\tline"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	pr.URL = "https://x/\x1b]0;evil\x07"
	if got := Render("{url}", pr); strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("url kept control characters: %q", got)
	}
	pr.Repo = "ac\x1bme/w\neb\u202e"
	if got := Render("{owner}|{repo}", pr); !strings.HasSuffix(got, "\n\nacme|web") {
		t.Fatalf("owner and repo kept control characters: %q", got)
	}
}

func TestRenderStripsFormatAndSeparatorCharacters(t *testing.T) {
	pr := testPR()
	pr.Title = "a\u202eb\u2066c\u200fd\u200be\u2028f\u2029g\ufeffh"
	if got := Render("{title}", pr); !strings.HasSuffix(got, "\n\nabcdefgh") {
		t.Fatalf("got %q", got)
	}
}

func TestRenderDoesNotExpandPlaceholdersInValues(t *testing.T) {
	pr := testPR()
	pr.Title = "{url}{number}"
	if got := Render("{title}", pr); !strings.HasSuffix(got, "\n\n{url}{number}") {
		t.Fatalf("got %q", got)
	}
}

func TestPromptFallbackChain(t *testing.T) {
	pr := testPR()
	it := func(s classify.State) classify.Item { return classify.Item{PR: pr, State: s} }
	cfg := cfgWith(map[string]string{"others_response": "RESP {number}", "own_waiting": "OWNW"}, nil)

	got, err := Prompt(cfg, pr, it(classify.WaitingOnAuthor), false)
	if err != nil || !strings.Contains(got, "RESP 42") {
		t.Fatalf("others_waiting fallback: %q, %v", got, err)
	}
	got, _ = Prompt(cfg, pr, it(classify.Handled), false)
	if !strings.Contains(got, "RESP 42") {
		t.Fatalf("others handled fallback: %q", got)
	}
	got, _ = Prompt(cfg, pr, it(classify.Handled), true)
	if !strings.Contains(got, "OWNW") || strings.Contains(got, "RESP") {
		t.Fatalf("own handled fallback: %q", got)
	}
	cfg.Prompts["handled"] = "DONE"
	if got, _ = Prompt(cfg, pr, it(classify.Handled), false); !strings.Contains(got, "DONE") {
		t.Fatalf("explicit handled: %q", got)
	}
}

func TestPromptPrefersRepoThenGlobalThenDefaultAndSkipsEmpty(t *testing.T) {
	pr := testPR()
	it := classify.Item{PR: pr, State: classify.NewDirect}
	cfg := cfgWith(map[string]string{"others_new": "GLOBAL"}, map[string]string{"others_new": "REPO"})
	if got, _ := Prompt(cfg, pr, it, false); !strings.Contains(got, "REPO") || strings.Contains(got, "GLOBAL") {
		t.Fatalf("repo: %q", got)
	}
	cfg = cfgWith(map[string]string{"others_new": "GLOBAL"}, map[string]string{"others_new": ""})
	if got, _ := Prompt(cfg, pr, it, false); !strings.Contains(got, "GLOBAL") {
		t.Fatalf("empty repo value must count as unset: %q", got)
	}
	cfg = cfgWith(map[string]string{"others_new": ""}, nil)
	if got, _ := Prompt(cfg, pr, it, false); !strings.Contains(got, "run a guided pr review on this pr, full scope, one at a time") {
		t.Fatalf("default: %q", got)
	}
}

func TestPromptWithNoKindIsNothingToSend(t *testing.T) {
	pr := testPR()
	_, err := Prompt(cfgWith(nil, nil), pr, classify.Item{PR: pr, State: "bogus"}, false)
	if !errors.Is(err, ErrNothingToSend) {
		t.Fatalf("got %v", err)
	}
}

func TestDefaultPromptsHaveNoPrrBinaryReference(t *testing.T) {
	pr := testPR()
	for _, s := range classify.States() {
		for _, mine := range []bool{false, true} {
			got, err := Prompt(cfgWith(nil, nil), pr, classify.Item{PR: pr, State: s}, mine)
			if err != nil {
				t.Fatalf("%s: %v", s, err)
			}
			for _, bad := range []string{"prr ", "prr`", "revdiff"} {
				if strings.Contains(got, bad) {
					t.Errorf("%s mine=%v: default mentions %q: %q", s, mine, bad, got)
				}
			}
		}
	}
	got, _ := Prompt(cfgWith(nil, nil), pr, classify.Item{PR: pr, State: classify.AwaitingHuman}, false)
	if !strings.HasSuffix(got, "With no merge since LAST, set base = LAST on the PR branch itself.") {
		t.Fatalf("others_response ends %q", got[len(got)-80:])
	}
}

const wantCheckout = "The PR is not checked out in this worktree yet: run gh pr checkout 42 --detach first."

func TestCheckoutSentenceAdded(t *testing.T) {
	pr := testPR()
	it := classify.Item{PR: pr, State: classify.NewDirect}
	got, _ := Prompt(cfgWith(nil, nil), pr, it, false)
	want := "https://github.com/acme/web/pull/42\n" + wantCheckout + "\n\nrun a guided pr review on this pr, full scope, one at a time"
	if got != want {
		t.Fatalf("default:\n got %q\nwant %q", got, want)
	}
	cfg := cfgWith(map[string]string{"others_new": "look at {url} please\nthen reply"}, nil)
	got, _ = Prompt(cfg, pr, it, false)
	want = "look at https://github.com/acme/web/pull/42 please\n" + wantCheckout + "\nthen reply"
	if got != want {
		t.Fatalf("override with url:\n got %q\nwant %q", got, want)
	}
	cfg = cfgWith(map[string]string{"others_new": "see {url}"}, nil)
	got, _ = Prompt(cfg, pr, it, false)
	if want = "see https://github.com/acme/web/pull/42\n" + wantCheckout; got != want {
		t.Fatalf("url on last line:\n got %q\nwant %q", got, want)
	}
}

func TestStartPromptIsTheURLLineAndTheCheckoutSentence(t *testing.T) {
	pr := testPR()
	pr.URL = "https://github.com/acme/web/pull/42\x1b[31m"
	if got, want := StartPrompt(pr), "https://github.com/acme/web/pull/42[31m\n"+wantCheckout; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanStripsControlAndFormatCharacters(t *testing.T) {
	if got, want := Clean("a\x1b[0m\x07b\u200bc\u2028d\te\n"), "a[0mbcde"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCheckoutSentenceNotDuplicated(t *testing.T) {
	pr := testPR()
	it := classify.Item{PR: pr, State: classify.NewDirect}
	cfg := cfgWith(map[string]string{"others_new": "run gh pr checkout {number} yourself, then review"}, nil)
	got, _ := Prompt(cfg, pr, it, false)
	if want := "https://github.com/acme/web/pull/42\n\nrun gh pr checkout 42 yourself, then review"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRequestChangesBodyHasNoURLOrCheckoutLine(t *testing.T) {
	pr := testPR()
	if got := RequestChangesBody(cfgWith(nil, nil), pr); got != "Requesting changes, see my comments for details." {
		t.Fatalf("default: %q", got)
	}
	cfg := cfgWith(map[string]string{"request_changes": "G {number}"}, map[string]string{"request_changes": "R {owner}/{repo} {title}"})
	if got := RequestChangesBody(cfg, pr); got != "R acme/web Fix the thing" {
		t.Fatalf("repo override: %q", got)
	}
	if got := RenderBody("x {number}", pr); got != "x 42" {
		t.Fatalf("RenderBody: %q", got)
	}
}

func TestUnconfiguredRepoIsAnError(t *testing.T) {
	pr := domaintest.PR("other/repo", 1)
	_, err := Prompt(cfgWith(nil, nil), pr, classify.Item{PR: pr, State: classify.NewDirect}, false)
	if err == nil || !strings.Contains(err.Error(), `repo "other/repo" is not configured`) {
		t.Fatalf("got %v", err)
	}
}

func TestPlanForEveryStateMatchesPrrDecisionTable(t *testing.T) {
	const tag, group, prompt = "pr-web-42", "web/Reviews", "P"
	res := func(st list.SessionState, running bool) link.Resolution {
		return link.Resolution{SessionID: "s1", Name: "mine", State: st, Running: running, Source: link.SourceExplicit}
	}
	send := Step{Kind: Send, SessionID: "s1", Prompt: prompt}
	cases := []struct {
		name    string
		res     link.Resolution
		steps   []Step
		confirm string
	}{
		{"none", link.Resolution{}, []Step{
			{Kind: EnsureGroup, Group: group},
			{Kind: Spawn, Name: tag, Group: group, Prompt: prompt},
		}, "will start pr-web-42 in web/Reviews"},
		{"live", res(list.SessionLive, true), []Step{send}, "send to mine"},
		{"working", res(list.SessionWorking, true), []Step{send}, "send to mine"},
		{"waiting", res(list.SessionWaiting, true), []Step{send}, "send to mine"},
		{"idle", res(list.SessionIdle, true), []Step{send}, "send to mine"},
		{"dead", res(list.SessionDead, false), []Step{{Kind: Revive, SessionID: "s1"}, send}, "will revive mine, then send"},
		{"archived running", res(list.SessionArchived, true), []Step{{Kind: Restore, SessionID: "s1"}, send}, "will restore mine, then send"},
		{"archived not running", res(list.SessionArchived, false), []Step{{Kind: Restore, SessionID: "s1"}, {Kind: Revive, SessionID: "s1"}, send}, "will restore and revive mine, then send"},
	}
	for _, c := range cases {
		got := PlanFor(c.res, tag, group, prompt)
		if !reflect.DeepEqual(got.Steps, c.steps) || got.Confirm != c.confirm {
			t.Errorf("%s:\n got %+v\nwant steps %+v confirm %q", c.name, got, c.steps, c.confirm)
		}
	}
	nameless := link.Resolution{SessionID: "s9", State: list.SessionIdle, Running: true}
	if got := PlanFor(nameless, tag, group, prompt); got.Confirm != "send to s9" {
		t.Errorf("nameless session: %q", got.Confirm)
	}
}

func TestValidatePromptRejectsDashSlashAndOverSized(t *testing.T) {
	for _, p := range []string{"/clear", "  \n/clear", "-x", "\t-x"} {
		if err := ValidatePrompt(p, false); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	if err := ValidatePrompt("fine - text /ok", true); err != nil {
		t.Errorf("fine rejected: %v", err)
	}
	big := strings.Repeat("a", 8001)
	if err := ValidatePrompt(big, true); err == nil {
		t.Error("over 8000 bytes accepted for send")
	}
	if err := ValidatePrompt(big, false); err != nil {
		t.Errorf("spawn prompts have no byte limit: %v", err)
	}
	if err := ValidatePrompt(strings.Repeat("a", 8000)+"  \n", true); err != nil {
		t.Errorf("limit is measured after trimming: %v", err)
	}
}
