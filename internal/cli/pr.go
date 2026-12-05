package cli

import (
	"context"
	"flag"
	"io"
	"os"
	"regexp"
	"strconv"

	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
)

const usagePRDiff = "pr diff <number> [--last <sha>]"

var lastSHAPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

func prSection() section {
	return prSectionWith(func(dir string) mailboxCommands { return sessioncmd.NewMailbox(dir) })
}

func prSectionWith(open func(string) mailboxCommands) section {
	return groupSection("Pull requests", "pr", "review a pull request in the review screen", prVerbsWith(open))
}

func prVerbsWith(open func(string) mailboxCommands) []command {
	return []command{prDiffCommand(open), prRepoCommand()}
}

func prDiffCommand(open func(string) mailboxCommands) command {
	return command{
		name:  "diff",
		usage: usagePRDiff,
		about: "point the user's review screen at a pull request checked out in this worktree; --last <sha> shows only what changed since that commit",
		run: func(args []string, caller func() string, configDir string) error {
			cwd, err := os.Getwd()
			if err != nil {
				cwd = "."
			}
			deps := prdiff.Deps{Info: prdiff.GHInfo, Fetch: prdiff.Fetch, Mailbox: open(configDir)}
			return runPRDiff(os.Stdout, deps, args, caller(), cwd)
		},
	}
}

func runPRDiff(out io.Writer, deps prdiff.Deps, args []string, sessionID, cwd string) error {
	set := newFlagSet(usagePRDiff)
	last := set.String("last", "", "show only the changes since this commit")
	operands, err := parseCommand(out, set, args, 1, 1)
	if err != nil {
		return err
	}
	number, err := strconv.Atoi(operands[0])
	if err != nil || number < 1 {
		return usageError(usagePRDiff)
	}
	lastGiven := false
	set.Visit(func(f *flag.Flag) { lastGiven = lastGiven || f.Name == "last" })
	if lastGiven && !lastSHAPattern.MatchString(*last) {
		return usageError(usagePRDiff)
	}
	message, err := prdiff.Review(context.Background(), deps, sessionID, cwd, number, *last)
	return printMessage(out, message, err)
}
