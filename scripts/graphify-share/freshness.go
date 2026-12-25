package main

import (
	"os/exec"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	freshnessCurrent  = "一致"
	freshnessStale    = "古い"
	freshnessAhead    = "先行"
	freshnessDiverged = "分岐"
	freshnessUnknown  = "不明"
)

func graphFreshness(run commandRunner, graphCommit string) (string, string) {
	out, err := run("git", "rev-parse", "--verify", "HEAD")
	head := strings.TrimSpace(out)
	if err != nil || !commitPattern.MatchString(head) {
		return freshnessUnknown, freshnessUnknown
	}
	if !commitPattern.MatchString(graphCommit) {
		return head, freshnessUnknown
	}
	if graphCommit == head {
		return head, freshnessCurrent
	}
	stale, known := isAncestor(run, graphCommit, head)
	if !known {
		return head, freshnessUnknown
	}
	if stale {
		return head, freshnessStale
	}
	ahead, known := isAncestor(run, head, graphCommit)
	switch {
	case !known:
		return head, freshnessUnknown
	case ahead:
		return head, freshnessAhead
	case !hasFullHistory(run):
		return head, freshnessUnknown
	default:
		return head, freshnessDiverged
	}
}

func hasFullHistory(run commandRunner) bool {
	out, err := run("git", "rev-parse", "--is-shallow-repository")
	return err == nil && strings.TrimSpace(out) == "false"
}

func isAncestor(run commandRunner, ancestor, descendant string) (bool, bool) {
	_, err := run("git", "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, true
	}
	var exitErr *exec.ExitError
	return false, xerrors.As(err, &exitErr) && exitErr.ExitCode() == 1
}
