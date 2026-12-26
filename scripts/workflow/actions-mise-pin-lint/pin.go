package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/lib/workflow"
)

// digestPrefixLength は、キャッシュのキーに入れる digest の先頭の桁数。
const digestPrefixLength = 8

const (
	versionEnv = "MISE_VERSION"
	digestEnv  = "MISE_SHA256"
)

// cacheActionRe は、キャッシュを出し入れする公式のアクション（actions/cache と、その restore と save）に当たる。
var cacheActionRe = regexp.MustCompile(`^actions/cache(?:/[a-z]+)?@`)

var errNoInstall = xerrors.New("mise を取得するステップ（env に " + versionEnv + " か " + digestEnv + " を持つもの）がありません" +
	"（env の名前を変えたなら、scripts/workflow/actions-mise-pin-lint を直してください）")

// misePin は setup-mise から読んだ値。読み取れない値は空。
type misePin struct {
	version string
	digest  string
	// cacheKeys は、mise の実行ファイルを出し入れするキャッシュのキー。読み取れないキーは空文字列。
	cacheKeys []string
}

// readPin は、mise を取得するステップの版と digest、そのステップが置く実行ファイルのキャッシュのキーを読む。
// 同じ定義の中の、ほかのキャッシュのキーは読まない。取得するステップが無ければ errNoInstall を返す。
func readPin(steps []workflow.Step) (misePin, error) {
	at := slices.IndexFunc(steps, func(step workflow.Step) bool {
		names := step.Field("env").Names()

		return slices.Contains(names, versionEnv) || slices.Contains(names, digestEnv)
	})
	if at == -1 {
		return misePin{}, errNoInstall
	}

	env := steps[at].Field("env")
	pin := misePin{version: env.Field(versionEnv).Text(), digest: env.Field(digestEnv).Text()}

	binary := env.Field("BINARY").Text()
	for _, step := range steps {
		with := step.Field("with")
		if cacheActionRe.MatchString(step.Field("uses").Text()) && cachesBinary(with.Field("path").Text(), binary) {
			pin.cacheKeys = append(pin.cacheKeys, with.Field("key").Text())
		}
	}

	return pin, nil
}

// cachesBinary は、キャッシュの paths（1 行に 1 つ）が mise の実行ファイルを含むかを返す。
// 実行ファイルの場所は binary のほかの式でも書けるので、ファイル名が mise のパスも含むものとする。
func cachesBinary(paths, binary string) bool {
	return slices.ContainsFunc(strings.Fields(paths), func(name string) bool {
		return path.Base(name) == "mise"
	}) || binary != "" && slices.Contains(strings.Split(strings.TrimSpace(paths), "\n"), binary)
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
	if len(pin.cacheKeys) == 0 || slices.Contains(pin.cacheKeys, "") {
		violations = append(violations, "キャッシュの key を読み取れません（取得のステップの BINARY か、mise という名前のファイルを path に持つキャッシュを探します）")
	}
	if len(violations) > 0 {
		return violations
	}

	prefix := pin.digest[:min(digestPrefixLength, len(pin.digest))]
	version := regexp.MustCompile(`(?:^|[^0-9A-Za-z.])` + regexp.QuoteMeta(pin.version) + `(?:$|[^0-9A-Za-z.])`)
	for _, key := range pin.cacheKeys {
		if !version.MatchString(key) {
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
