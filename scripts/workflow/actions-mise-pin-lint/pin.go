package main

import (
	"fmt"
	"strings"
)

// digestPrefixLength は、キャッシュのキーに入れる digest の先頭の桁数。
const digestPrefixLength = 8

// misePin は setup-mise から読んだ値。読み取れない値は空文字列。
type misePin struct {
	version  string
	digest   string
	cacheKey string
}

func readPin(source string) misePin {
	return misePin{
		version:  readYAMLValue(source, "MISE_VERSION"),
		digest:   readYAMLValue(source, "MISE_SHA256"),
		cacheKey: readYAMLValue(source, "key"),
	}
}

// readYAMLValue は、source で最初に現れる key の値を返す。無いときも空のときも空文字列。
func readYAMLValue(source, key string) string {
	for line := range strings.SplitSeq(source, "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), key+":"); found {
			return strings.TrimSpace(value)
		}
	}

	return ""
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
	if pin.cacheKey == "" {
		violations = append(violations, "キャッシュの key を読み取れません")
	}
	if len(violations) > 0 {
		return violations
	}

	if !strings.Contains(pin.cacheKey, pin.version) {
		violations = append(violations,
			fmt.Sprintf("キャッシュキーが版を含んでいません（版 %s / キー %s）", pin.version, pin.cacheKey))
	}

	prefix := pin.digest[:min(digestPrefixLength, len(pin.digest))]
	if !strings.Contains(pin.cacheKey, prefix) {
		violations = append(violations,
			fmt.Sprintf("キャッシュキーが digest の先頭 %d 桁を含んでいません（%s / キー %s）",
				digestPrefixLength, prefix, pin.cacheKey))
	}

	return violations
}
