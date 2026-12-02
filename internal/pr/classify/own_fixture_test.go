package classify_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

// fixturePR reads one PR through the real reader from a GitHub fixture, so the fixture shape
// and the classifier are tested together.
func fixturePR(t *testing.T, name string) domain.PR {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "github", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	f := &exec.Fake{Script: []exec.Result{{Out: b}}}
	res, err := github.NewReader(f).Fetch(context.Background(), "acme/widgets")
	if err != nil || len(res.PRs) != 1 {
		t.Fatalf("fetch %s: %d PRs, %v", name, len(res.PRs), err)
	}
	return res.PRs[0]
}

var fixtureRules = classify.Rules{Login: "pr-author", Bots: []string{"bot-a"}}

func TestOwn_3644ApprovedBodyThenMyCommentIsApproved(t *testing.T) {
	pr := fixturePR(t, "own-approved-body-only.json")
	if pr.ReviewDecision != "APPROVED" || len(pr.Threads) != 0 || len(pr.Comments) != 1 {
		t.Fatalf("fixture shape: decision %q threads %d comments %d", pr.ReviewDecision, len(pr.Threads), len(pr.Comments))
	}
	items := classify.Own([]domain.PR{pr}, fixtureRules)
	if len(items) != 1 {
		t.Fatalf("%d items", len(items))
	}
	it := items[0]
	if it.State != classify.Approved || it.Rank != 4 {
		t.Errorf("state/rank = %s/%d, want approved/4 (never replied)", it.State, it.Rank)
	}
	if !it.HumanApproved || it.Inline {
		t.Errorf("HumanApproved/Inline = %v/%v, want true/false", it.HumanApproved, it.Inline)
	}
}

func TestOwn_ApprovedInlineFixtureIsApprovedInline(t *testing.T) {
	items := classify.Own([]domain.PR{fixturePR(t, "own-approved-inline.json")}, fixtureRules)
	if len(items) != 1 || items[0].State != classify.ApprovedInline || items[0].Rank != 3 {
		t.Fatalf("items %+v, want one approved_inline rank 3", items)
	}
}
