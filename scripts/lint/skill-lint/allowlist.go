package main

const (
	allowlistFile = "scripts/lint/skill-lint/allowlist.go"

	dbArgumentDeny = "Codex は、`DB=` で相手を選ぶ汎用の DB 操作を止める（.codex/README.md）"
	stepsDeny      = "Codex の規則は語の完全一致で、段数を付けた名前の全体を書けない"
	setupDeny      = "未対応。Claude の deny に、初期化の撤去のターゲットがそろっていない"
	renamedDeny    = "未対応。Claude の deny は、改名前の `fix-collation` を指している"
)

var (
	platformOnlySkills = []declaredSkill{
		{"cluster-bootstrap", "Claude Code の窓の間のメッセージを前提にクラスタを立ち上げる。Codex の窓は加わらない"},
		{"cluster-lead", "Claude Code の窓の間のメッセージを前提にした統括の運用。Codex の窓は加わらない"},
		{"cluster-worker", "Claude Code の窓の間のメッセージを前提にした worker の作法。Codex の窓は加わらない"},
		{"graphify-code", "Codex 側へ未移植。人が sync-ai で移植するまでの間だけ片側に置く（#2076）"},
	}

	externalSkills = []declaredSkill{
		{"graphify", "graphifyy が同梱（版は python/graphify.in、解決結果は python/graphify.txt）"},
	}

	oneSidedDenies = []oneSidedDeny{
		{"db-drop-tables", codexSide, dbArgumentDeny},
		{"db-local-migrate-down-%", claudeSide, stepsDeny},
		{"db-migrate-ci-down-%", claudeSide, stepsDeny},
		{"db-migrate-down-%", claudeSide, stepsDeny},
		{"db-migrate-up", codexSide, dbArgumentDeny},
		{"db-reinit", codexSide, dbArgumentDeny},
		{"db-seed", codexSide, dbArgumentDeny},
		{"db-test-migrate-down-%", claudeSide, stepsDeny},
		{"setup-remove-boilerplate-identity", codexSide, setupDeny},
		{"setup-remove-licensed-scanners", codexSide, setupDeny},
		{"setup-verify", codexSide, setupDeny},
		{"sql-fix-collation", codexSide, renamedDeny},
		{"sql-fix-collation-ci", codexSide, renamedDeny},
	}
)

type declaredSkill struct {
	name   string
	reason string
}
