package github

import (
	"errors"
	"fmt"
	"strings"
)

// MergePlan is what Merge sends: the merge queue (no method flag) or one method, with --auto.
type MergePlan struct {
	Queue  bool
	Method string
	Auto   bool
}

// PlanMerge picks the merge queue when the repo has one and the PR targets its default branch,
// else the configured method, else the repo's default method, else the only allowed one. mode is
// the merge_mode config: "auto" adds --auto, "" or "default" does not.
func PlanMerge(info RepoInfo, prBase, mode, configMethod string) (MergePlan, error) {
	var plan MergePlan
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto":
		plan.Auto = true
	case "", "default":
	default:
		return MergePlan{}, fmt.Errorf("config merge_mode %q must be auto or default", mode)
	}
	if info.MergeQueue && info.DefaultBranch != "" && prBase == info.DefaultBranch {
		plan.Queue = true
		return plan, nil
	}
	method, err := mergeMethod(info, configMethod)
	if err != nil {
		return MergePlan{}, err
	}
	plan.Method = method
	return plan, nil
}

func mergeMethod(info RepoInfo, configMethod string) (string, error) {
	if cfg := strings.ToLower(strings.TrimSpace(configMethod)); cfg != "" {
		if !validMethod(cfg) {
			return "", fmt.Errorf("config merge_method %q must be merge, squash or rebase", configMethod)
		}
		return cfg, nil
	}
	if def := strings.ToLower(info.DefaultMergeMethod); validMethod(def) {
		return def, nil
	}
	if len(info.Allowed) == 1 && validMethod(info.Allowed[0]) {
		return info.Allowed[0], nil
	}
	return "", errors.New("no merge method available: set merge_method in the repo config")
}

func validMethod(m string) bool { return m == "merge" || m == "squash" || m == "rebase" }
