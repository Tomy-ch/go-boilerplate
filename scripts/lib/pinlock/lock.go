// Package pinlock は、固定した版の lockfile を読み取ります。
package pinlock

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var (
	// ErrInvalidLine は、lockfile に代入として解釈できない行があった場合のエラーです。
	ErrInvalidLine = xerrors.New("lockfile に解釈できない行があります")
	// ErrDuplicateKey は、lockfile に同一キーが複数回現れた場合のエラーです。
	ErrDuplicateKey = xerrors.New("lockfile にキーの重複があります")
)

// IsIgnorable は、Read のエラーのうち、lockfile がまだ無いだけで続行してよいものかを判定します。nil も true です。
func IsIgnorable(err error) bool {
	return err == nil || xerrors.Is(err, os.ErrNotExist)
}

// Read は lockfile を、参照から固定した値への対応として読みます。entry は 1 行の代入に当たり、
// 1 つ目の組がキー、2 つ目の組が値です。resolve は、直し方としてエラーに載せるコマンドです。
//
// 空行とコメント行以外で代入として解釈できない行、および既出キーの再定義はエラーにします。読み飛ばしや
// 後勝ちの上書きは、そのエントリが「存在しない」あるいは「行順で決まる」状態を警告なく作り、lockfile が
// SSOT として機能しなくなります。
func Read(path string, entry *regexp.Regexp, resolve string) (map[string]string, error) {
	f, err := os.Open(path) //nolint:gosec // path is constructed from cwd + literal filename
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	lock := map[string]string{}

	sc := bufio.NewScanner(f)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		m := entry.FindStringSubmatch(line)
		if m == nil {
			return nil, xerrors.Wrap(ErrInvalidLine,
				fmt.Sprintf("%d 行目: %q（%s を実行するか該当行を削除してください）", lineNo, line, resolve))
		}

		if _, dup := lock[m[1]]; dup {
			return nil, xerrors.Wrap(ErrDuplicateKey,
				fmt.Sprintf("%d 行目: %q（%s を実行するか重複行を削除してください）", lineNo, m[1], resolve))
		}

		lock[m[1]] = m[2]
	}

	return lock, sc.Err()
}
