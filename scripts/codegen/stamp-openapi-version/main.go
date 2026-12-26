// Package main は、release/vX.Y.Z のブランチ名から OpenAPI の info.version を X.Y.Z へ書き換えるツール。
//
// 使い方:
//
//	go run ./scripts/codegen/stamp-openapi-version [<ref>]
//
// <ref> を省くと環境変数 GITHUB_REF_NAME を使う。release/vX.Y.Z 以外の ref では何も書かずに正常終了する。
package main

import (
	"fmt"
	"io"
	"log"
	"os"

	"go-boilerplate/pkg/xerrors"
)

const (
	openAPIPath = "openapi/openapi.yaml"
	fileMode    = 0o644
)

var errVersionMissing = xerrors.New("openapi/openapi.yaml に info.version 行が見つかりません")

func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], os.Getenv("GITHUB_REF_NAME"), openAPIPath, os.Stdout); err != nil {
		log.Fatalf("%v", err)
	}
}

func run(args []string, defaultRef, specPath string, stdout io.Writer) error {
	ref := defaultRef
	if len(args) > 0 {
		ref = args[0]
	}

	plan, err := planStamp(ref, func() (string, error) {
		content, err := os.ReadFile(specPath) //nolint:gosec // main が渡す固定のパス

		return string(content), xerrors.Wrap(err, "failed to read spec")
	})
	if err != nil {
		return err
	}

	var message string

	switch plan.kind {
	case stampSkip:
		message = fmt.Sprintf("ref '%s' は release/vX.Y.Z 形式ではないため version stamp をスキップします", ref)
	case stampMissing:
		return errVersionMissing
	case stampUnchanged:
		message = fmt.Sprintf("info.version は既に %s（変更なし）", plan.to)
	case stampWrite:
		if err := os.WriteFile(specPath, []byte(plan.content), fileMode); err != nil {
			return xerrors.Wrap(err, "failed to write spec")
		}

		message = fmt.Sprintf("info.version: %s → %s", plan.from, plan.to)
	}

	_, err = fmt.Fprintln(stdout, message)

	return xerrors.Wrap(err, "failed to write result")
}
