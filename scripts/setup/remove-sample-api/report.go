package main

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/markertree"
)

const (
	removeCommand = "make " + removeTarget
	removeTarget  = "setup-remove-sample-api"
	restoreHint   = "撤去の途中で止まりました。Git で撤去の前へ戻してから、やり直してください。" +
		"戻した後も、番号を詰めた名前のファイルが database/migrations に未追跡で残っていれば、上の一覧で元の名前を確かめてください。" +
		"元のファイルが Git で戻っていれば残ったほうを消し、戻っていなければ、それが唯一の中身なので元の名前へ直してください"
)

var remainingSteps = []string{
	"make db-local-reinit",
	"make db-test-reinit",
	"make gen-api gen-query",
	"make tidy-lib",
	"make go-fix go-lint",
	"go run ./scripts/setup/verify-sample-removal",
}

type removal struct {
	deleted    []string
	stripped   []markertree.File
	undeclared []string
	renumbered []renumbering
	before     gitcommit.State // 撤去を始める前の状態
}

func describeStart(root string, dryRun bool) string {
	text := "🧹 台帳に登録したサンプルの削除を開始します。\n   ルート: " + root + "\n"
	if dryRun {
		text += "   モード: dry-run（ファイルは変更しません）\n"
	}

	return text
}

func describeRemoval(result removal, dryRun bool) string {
	labels := []string{"削除完了", "マーカー除去完了", "宣言の除去完了", "番号の詰め直し完了"}
	if dryRun {
		labels = []string{"【Dry Run】削除対象", "【Dry Run】マーカー除去対象", "【Dry Run】宣言の除去対象", "【Dry Run】番号の詰め直し対象"}
	}

	return describeDeleted(labels[0], result.deleted) +
		describeStripped(labels[1], result.stripped) +
		describeUndeclared(labels[2], result, dryRun) +
		describeRenumbered(labels[3], result.renumbered)
}

func describeDeleted(label string, deleted []string) string {
	var (
		text    strings.Builder
		missing []string
	)

	fmt.Fprintf(&text, "\n%s: %d パス\n", label, len(deleted))

	for _, domain := range sampleDomains {
		var items []string

		for _, rel := range domain.paths {
			if slices.Contains(deleted, rel) {
				items = append(items, rel)
			} else {
				missing = append(missing, rel)
			}
		}

		if len(items) > 0 {
			fmt.Fprintf(&text, "\n[%s] %s\n%s", domain.name, domain.description, bullets(items))
		}
	}

	if len(missing) > 0 {
		fmt.Fprintf(&text, "\n🟡 既に存在しない（スキップ）: %d パス\n%s", len(missing), bullets(missing))
	}

	return text.String()
}

func describeStripped(label string, stripped []markertree.File) string {
	items := make([]string, 0, len(stripped))
	for _, item := range stripped {
		items = append(items, fmt.Sprintf("%s (%d 行)", item.Path, item.Removed))
	}

	return fmt.Sprintf("\n%s: %d ファイル\n", label, len(stripped)) + bullets(items)
}

func describeUndeclared(label string, result removal, dryRun bool) string {
	items := slices.DeleteFunc(slices.Clone(result.undeclared), func(rel string) bool {
		// dry-run では印を落とした結果が書かれないので、同じファイルが 2 つの一覧に出る。
		return dryRun && slices.ContainsFunc(result.stripped, func(item markertree.File) bool { return item.Path == rel })
	})
	if len(items) == 0 {
		return ""
	}

	return fmt.Sprintf("\n%s: %d ファイル\n", label, len(items)) + bullets(items)
}

func describeRenumbered(label string, renumbered []renumbering) string {
	if len(renumbered) == 0 {
		return ""
	}

	items := make([]string, 0, len(renumbered))
	for _, item := range renumbered {
		items = append(items, item.From+" -> "+path.Base(item.To))
	}

	return fmt.Sprintf("\n%s: %d ファイル\n", label, len(items)) + bullets(items)
}

func describeDryRunEnd() string {
	return "\n次の手順:\n  実削除: `" + removeCommand + "`（再生成・整形・検証まで続けて実行します）\n"
}

func describeEmptied(emptied []string) string {
	if len(emptied) == 0 {
		return ""
	}

	return fmt.Sprintf("\n🧹 空になったディレクトリを取り除きました: %d 件\n", len(emptied)) + bullets(emptied)
}

func describeShared(removed []string) string {
	var text strings.Builder

	for _, rel := range removed {
		text.WriteString("🧹 初期化ツールは既に消えているため、" + strings.TrimPrefix(rel, "scripts/") + " も撤去しました。\n")
	}

	return text.String()
}

func describeEnd() string {
	return "\n✅ 削除とマーカー除去が完了しました。\n   続けて、次を上から順に実行してください（" + removeCommand +
		" 経由で実行した場合は自動で続行されます）:\n" + bullets(remainingSteps)
}

func bullets(items []string) string {
	var text strings.Builder

	for _, item := range items {
		text.WriteString("  - " + item + "\n")
	}

	return text.String()
}
