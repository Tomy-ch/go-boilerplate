// Package cooldown は、版の公開からの日数を見る検査に共通の部品です。
package cooldown

import (
	"fmt"
	"os"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	minFenceLen = 3 // CommonMark のフェンス下限
	outputPerm  = 0o600
)

// EscapeModulePath は module path を proxy のパス表記へ変換します。proxy は大文字を `!` + 小文字で
// 受けるため、未エスケープのまま問い合わせると 404 になり「存在しないバージョン」に化けます。
func EscapeModulePath(path string) string {
	var b strings.Builder
	for _, r := range path {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WriteFenced は見出しと、フェンスで包んだ本体を b に書きます。フェンスの長さは本体から決めるので、
// 本体に何が入っていても、フェンスを閉じて外の Markdown へ抜けることはありません。
func WriteFenced(b *strings.Builder, heading string, lines []string) {
	body := strings.Join(lines, "\n")
	fence := fenceFor(body)
	fmt.Fprintf(b, "## %s (%d)\n\n%stext\n%s\n%s\n\n", heading, len(lines), fence, body, fence)
}

// AppendOutput は後続ステップ用に件数を GITHUB_OUTPUT の path へ追記します。
func AppendOutput(path string, findings, audited, blocking int) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, outputPerm) //nolint:gosec // path は GITHUB_OUTPUT（ランナー提供）
	if err != nil {
		return xerrors.Wrap(err, "open GITHUB_OUTPUT")
	}
	defer func() { _ = f.Close() }()
	_, err = fmt.Fprintf(f, "findings=%d\naudited=%d\nblocking=%d\n", findings, audited, blocking)
	return err
}

func fenceFor(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	return strings.Repeat("`", max(minFenceLen, longest+1))
}
