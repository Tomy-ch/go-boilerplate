// Package ghtarget は、git と gh が同じリポジトリを相手にするかを確かめます。
package ghtarget

import (
	"os"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const ownerAndName = 2

var (
	// ErrOverridden は、環境変数 GH_REPO が在ることを表す。
	ErrOverridden = xerrors.New("❌ 環境変数 GH_REPO が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"GH_REPO を外してから、もう一度実行してください")
	// ErrOtherRemotes は、origin のほかに remote が在ることを表す。
	ErrOtherRemotes = xerrors.New("が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"git remote remove <名前> で消してから、もう一度実行してください。" +
		"消した remote は、終わった後で足し直せます。消す前に git remote -v で URL を控えてください")
	// ErrMarked は、gh の既定の印が origin でないことを表す。
	ErrMarked = xerrors.New("❌ gh の既定が、origin と違うリポジトリになっています。" +
		"git config --unset-all remote.origin.gh-resolved で外してから、もう一度実行してください。" +
		"外しても止まるときは、git config --show-origin --get-all remote.origin.gh-resolved で、書かれている場所を確かめてください")
	// ErrOriginSplit は、origin の読み取り先と push 先の「所有者/名前」が違うことを表す。
	ErrOriginSplit = xerrors.New("❌ origin の読み取り先と push 先が、違うリポジトリです。" +
		"git remote -v で確かめ、読み取り先は git remote set-url origin <URL>、" +
		"push 先は git remote set-url --push origin <URL> でそろえてから、もう一度実行してください")
)

// Output は、コマンドを走らせて標準出力を返す関数です。
type Output func(name string, args ...string) (string, error)

// Inspect は、gh の相手か origin の push 先が、origin の読み取り先と違うリポジトリになり得る設定が在れば失敗します。
// リポジトリは「所有者/名前」で見比べ、ホストの違いは見ません。output は、コマンドを走らせて標準出力を返す関数です。
func Inspect(output Output) error {
	// gh は、相手を指定しないと、remote の名前、ホスト、既定の印、読み取り先の URL から選ぶ。
	if os.Getenv("GH_REPO") != "" {
		return ErrOverridden
	}

	listed, err := output("git", "remote")
	if err != nil {
		return err
	}

	remotes := parseLines(listed)
	if len(remotes) == 0 {
		return nil
	}

	if others := slices.DeleteFunc(remotes, func(name string) bool { return name == "origin" }); len(others) > 0 {
		return xerrors.Wrap(ErrOtherRemotes, "❌ remote 【"+strings.Join(others, ", ")+"】")
	}

	mark, err := output("git", "config", "--default", "", "--get", "remote.origin.gh-resolved")
	if err != nil {
		return err
	}

	if chosen := strings.TrimSpace(mark); chosen != "" && chosen != "base" {
		return ErrMarked
	}

	return inspectOriginURLs(output)
}

func inspectOriginURLs(output Output) error {
	fetchURL, err := originURLs(output)
	if err != nil {
		return err
	}

	pushURLs, err := originURLs(output, "--push", "--all")
	if err != nil {
		return err
	}

	target := repositoryOf(strings.TrimSpace(fetchURL))

	for _, destination := range parseLines(pushURLs) {
		if !strings.EqualFold(repositoryOf(destination), target) {
			return ErrOriginSplit
		}
	}

	return nil
}

func originURLs(output Output, options ...string) (string, error) {
	return output("git", slices.Concat([]string{"remote", "get-url"}, options, []string{"origin"})...)
}

// repositoryOf は、remote の URL の「所有者/名前」を返す。同じリポジトリでも、ホストの書き方は接続の方式で変わる。
func repositoryOf(address string) string {
	path := strings.TrimSuffix(strings.TrimRight(address, "/"), ".git")
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == ':' })

	return strings.Join(parts[max(0, len(parts)-ownerAndName):], "/")
}

// parseLines は、コマンド出力を空行を除いた行の並びへ変換します。
func parseLines(out string) []string {
	lines := make([]string, 0)

	for line := range strings.SplitSeq(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}

	return lines
}
