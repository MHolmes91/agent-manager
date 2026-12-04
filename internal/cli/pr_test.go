package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
)

type recordingMailbox struct{ calls []string }

func (m *recordingMailbox) ReviewRepo(sessionID, target string) (string, error) {
	m.calls = append(m.calls, "repo "+sessionID+" "+target)
	return "", nil
}

func (m *recordingMailbox) ReviewBase(sessionID, cwd, ref string) (string, error) {
	m.calls = append(m.calls, "base "+sessionID+" "+cwd+" "+ref)
	return "", nil
}

func (m *recordingMailbox) ReviewScope(sessionID, scope string) (string, error) {
	m.calls = append(m.calls, "scope "+sessionID+" "+scope)
	return "", nil
}

func TestPRDiffUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no operand":        {},
		"zero":              {"0"},
		"negative":          {"-1"},
		"not a number":      {"abc"},
		"non-hex last":      {"12", "--last", "xyz1234"},
		"short last":        {"12", "--last", "abc12"},
		"empty last":        {"12", "--last", ""},
		"empty last=":       {"12", "--last="},
		"last first, empty": {"--last", "", "12"},
	}
	for label, args := range cases {
		err := runPRDiff(&bytes.Buffer{}, prdiff.Deps{}, args, "abcd1234", t.TempDir())
		if err == nil || !strings.HasPrefix(err.Error(), "usage: agent-manager pr diff") {
			t.Errorf("%s: err = %v", label, err)
		}
	}
}

func prGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestPRDiffCallsReview(t *testing.T) {
	root := t.TempDir()
	prGit(t, root, "init", "-q", "-b", "main")
	commit := func(content string) string {
		if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		prGit(t, root, "add", "-A")
		prGit(t, root, "commit", "-q", "-m", content)
		return prGit(t, root, "rev-parse", "HEAD")
	}
	last := commit("a")
	head := commit("b")
	top := prGit(t, root, "rev-parse", "--show-toplevel")

	cases := map[string]struct {
		args []string
		base string
	}{
		"last after operand":  {[]string{"12", "--last", last[:7]}, last},
		"last before operand": {[]string{"--last", last[:7], "12"}, last},
		"last equals":         {[]string{"12", "--last=" + last[:7]}, last},
		"full sha":            {[]string{"12", "--last", last}, last},
		"no last":             {[]string{"12"}, "refs/am-pr/12/base"},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			var gotNumber int
			mailbox := &recordingMailbox{}
			deps := prdiff.Deps{
				Info: func(_ context.Context, _, _ string, number int) (prdiff.Info, error) {
					gotNumber = number
					return prdiff.Info{BaseBranch: "main", HeadSHA: head}, nil
				},
				Fetch: func(_ context.Context, repoRoot, _ string, number int, _ string) (prdiff.Refs, error) {
					refs := prdiff.Refs{Head: fmt.Sprintf("refs/am-pr/%d/head", number), Base: fmt.Sprintf("refs/am-pr/%d/base", number)}
					prGit(t, repoRoot, "update-ref", refs.Head, head)
					prGit(t, repoRoot, "update-ref", refs.Base, last)
					return refs, nil
				},
				Mailbox: mailbox,
			}

			out := &bytes.Buffer{}
			if err := runPRDiff(out, deps, c.args, "abcd1234", root); err != nil {
				t.Fatalf("runPRDiff: %v", err)
			}
			if gotNumber != 12 {
				t.Fatalf("number = %d, want 12", gotNumber)
			}
			want := "since your last review at " + last[:7]
			if label == "no last" {
				want = "showing the full PR diff"
			}
			if !strings.Contains(out.String(), want) {
				t.Fatalf("output = %q, want %q", out.String(), want)
			}
			wantCalls := []string{
				"repo abcd1234 " + top,
				"base abcd1234 " + root + " " + c.base,
				"scope abcd1234 branch",
			}
			if strings.Join(mailbox.calls, "|") != strings.Join(wantCalls, "|") {
				t.Fatalf("mailbox calls = %q, want %q", mailbox.calls, wantCalls)
			}
		})
	}
}

func TestPRDiffHelpPrintsUsage(t *testing.T) {
	out := &bytes.Buffer{}
	err := runPRDiff(out, prdiff.Deps{}, []string{"-h"}, "abcd1234", t.TempDir())
	if !errors.Is(err, ErrUsageShown) {
		t.Fatalf("err = %v, want ErrUsageShown", err)
	}
	if !strings.Contains(out.String(), "usage: agent-manager "+usagePRDiff) {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRegisteredPRVerbDispatches(t *testing.T) {
	resolve := func() string { return "abcd1234" }
	err := Commands("dev", sampleSpecs)["pr"]([]string{"diff", "-h"}, resolve, t.TempDir())
	if !errors.Is(err, ErrUsageShown) {
		t.Fatalf("pr diff -h: %v, want ErrUsageShown", err)
	}
}

func TestHelpListsPR(t *testing.T) {
	if got := Help("test", false); !strings.Contains(got, "agent-manager pr diff <number> [--last <sha>]") {
		t.Fatalf("help lacks pr diff:\n%s", got)
	}
}
