package metrics

import (
	"regexp"
	"testing"

	"go-boilerplate/internal/observability/testkit"
)

// metricHeaderRe は、描画の見出しから計装名を捕捉します。
var metricHeaderRe = regexp.MustCompile(`(?m)^\S+ (\S+) .*$`)

// histogramBucketsRe は、histogram の点に付く境界と区間ごとの件数を捕捉します。
var histogramBucketsRe = regexp.MustCompile(` (?:bounds|buckets)=\[[^\]]*\]`)

// RenderPoints は、計上した点だけを、計装名とその下の点の並びで返します。
// 単位・説明・種類・区間は、期待値のファイルと比べる試験が固定します。
func RenderPoints(t *testing.T, rec *testkit.MetricRecorder) string {
	t.Helper()

	return histogramBucketsRe.ReplaceAllString(metricHeaderRe.ReplaceAllString(rec.Render(t), "$1"), "")
}
