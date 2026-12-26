package main

import (
	"fmt"
	"slices"
	"strings"

	"go-boilerplate/scripts/lib/workflow"
)

// digestPrefixLength は、キャッシュのキーに入れる digest の先頭の桁数。
const digestPrefixLength = 8

// misePin は setup-mise から読んだ値。読み取れない値は空。
type misePin struct {
	version string
	digest  string
	// cacheKeys は、mise の実行ファイルを出し入れするキャッシュのキー。
	cacheKeys []string
}

// readPin は、mise を取得するステップの版と digest、そのステップが置く実行ファイルのキャッシュのキーを読む。
// 同じ定義の中の、ほかのキャッシュのキーは読まない。
func readPin(steps []workflow.Step) misePin {
	at := slices.IndexFunc(steps, func(step workflow.Step) bool {
		return step.Field("env").Field("MISE_VERSION").Exists()
	})
	if at == -1 {
		return misePin{}
	}

	env := steps[at].Field("env")
	pin := misePin{version: env.Field("MISE_VERSION").Text(), digest: env.Field("MISE_SHA256").Text()}

	binary := env.Field("BINARY").Text()
	for _, step := range steps {
		with := step.Field("with")
		if key := with.Field("key").Text(); key != "" && binary != "" && with.Field("path").Text() == binary {
			pin.cacheKeys = append(pin.cacheKeys, key)
		}
	}

	return pin
}

// findViolations は、読み取れない値を先に報告する。すべて読めたときだけ、キーとの一致を調べる。
func findViolations(pin misePin) []string {
	var violations []string
	if pin.version == "" {
		violations = append(violations, "MISE_VERSION を読み取れません")
	}
	if pin.digest == "" {
		violations = append(violations, "MISE_SHA256 を読み取れません")
	}
	if len(pin.cacheKeys) == 0 {
		violations = append(violations, "キャッシュの key を読み取れません（取得のステップの BINARY と同じ path を持つキャッシュを探します）")
	}
	if len(violations) > 0 {
		return violations
	}

	prefix := pin.digest[:min(digestPrefixLength, len(pin.digest))]
	for _, key := range pin.cacheKeys {
		if !strings.Contains(key, pin.version) {
			violations = append(violations,
				fmt.Sprintf("キャッシュキーが版を含んでいません（版 %s / キー %s）", pin.version, key))
		}
		if !strings.Contains(key, prefix) {
			violations = append(violations,
				fmt.Sprintf("キャッシュキーが digest の先頭 %d 桁を含んでいません（%s / キー %s）",
					digestPrefixLength, prefix, key))
		}
	}

	return violations
}
