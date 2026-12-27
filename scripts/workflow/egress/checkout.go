package main

import (
	"fmt"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/workflow"
)

const (
	checkoutAction    = "actions/checkout"
	committerEmailEnv = "GIT_COMMITTER_EMAIL"
	committerEmail    = "ci@example.invalid"
)

var errCheckoutEmail = xerrors.New("actions/checkout のステップの env に " + committerEmailEnv + ": " + committerEmail +
	" がありません（無いと git が実行機の名前を引き、通信の制限で待つことがあります）")

func checkCheckouts(root string) error {
	files, err := workflow.Load(root)
	if err != nil {
		return err
	}

	var missing []string
	for _, file := range files {
		missing = append(missing, checkoutsWithoutEmail(file)...)
	}
	if len(missing) > 0 {
		return xerrors.Wrap(errCheckoutEmail, strings.Join(missing, ", "))
	}

	return nil
}

func checkoutsWithoutEmail(file workflow.File) []string {
	var missing []string
	for _, job := range file.Jobs {
		for _, step := range job.Steps {
			uses := step.Field("uses")
			if !isCheckout(uses.Text()) || step.Field("env").Field(committerEmailEnv).Text() == committerEmail {
				continue
			}
			missing = append(missing, fmt.Sprintf("%s:%d（ジョブ %s）", file.Path, uses.Line, job.ID))
		}
	}

	return missing
}

func isCheckout(uses string) bool {
	action, _, pinned := strings.Cut(uses, "@")

	return pinned && strings.EqualFold(strings.TrimRight(action, "/"), checkoutAction)
}
