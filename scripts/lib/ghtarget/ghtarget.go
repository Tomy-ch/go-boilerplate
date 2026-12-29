// Package ghtarget は、git と gh が同じリポジトリを相手にするかを確かめます。
package ghtarget

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const ownerAndName = 2

var (
	// ErrConfigOverridden は、環境変数 GIT_CONFIG の値が空でないことを表す。
	ErrConfigOverridden = xerrors.New("❌ 環境変数 GIT_CONFIG が在ると、git の実際の設定を確かめられません。何も変えずに止めました。" +
		"GIT_CONFIG を外してから、もう一度実行してください")
	// ErrDelegated は、remote.origin.vcs が在ることを表す。
	ErrDelegated = xerrors.New("❌ git の設定 remote.origin.vcs が在ると、git が origin の URL と違う相手につなぐことがあります。何も変えずに止めました。" +
		"git config --show-origin --get-all remote.origin.vcs で書かれている場所を確かめ、外してから、もう一度実行してください")
	// ErrOverridden は、環境変数 GH_REPO の値が空でないことを表す。
	ErrOverridden = xerrors.New("❌ 環境変数 GH_REPO が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"GH_REPO を外してから、もう一度実行してください")
	// ErrOtherRemotes は、origin でない remote が在ることを表す。
	ErrOtherRemotes = xerrors.New("が在ると、gh が origin と違うリポジトリを変えることがあります。" +
		"git remote remove <名前> で消してから、もう一度実行してください。" +
		"消した remote は、終わった後で足し直せます。消す前に git remote -v で URL を控えてください")
	// ErrMarked は、remote.origin.gh-resolved に、空でも base でもない値が在ることを表す。
	ErrMarked = xerrors.New("❌ gh の既定が、origin と違うリポジトリになっています。" +
		"git config --unset-all remote.origin.gh-resolved で外してから、もう一度実行してください。" +
		"外しても止まるときは、git config --show-origin --get-all remote.origin.gh-resolved で、書かれている場所を確かめてください")
	// ErrOriginSplit は、origin の読み取り先と push 先が違うリポジトリであることを表す。
	ErrOriginSplit = xerrors.New("❌ origin の読み取り先と push 先が、違うリポジトリです。" +
		"git remote -v で確かめ、読み取り先は git remote set-url origin <URL>、" +
		"push 先は git remote set-url --push origin <URL> でそろえてから、もう一度実行してください")
)

// Output は、コマンドを走らせて標準出力を返す関数です。
type Output func(name string, args ...string) (string, error)

// InspectSettings は、Inspect が読む設定や URL と、git の実際の相手がずれる設定が在れば失敗します。
// Inspect より先に呼んでください。
func InspectSettings(output Output) error {
	// GIT_CONFIG が在ると、git config だけがそのファイルを読み、git push は実際の設定を使う。
	if os.Getenv("GIT_CONFIG") != "" {
		return ErrConfigOverridden
	}

	helpers, err := valuesOf(output, "remote.origin.vcs")
	if err != nil {
		return err
	}

	// 値が何でも、git は URL に関わらず別のコマンドに接続を任せる。
	if len(helpers) > 0 {
		return ErrDelegated
	}

	return nil
}

// Inspect は、gh の相手か origin の push 先が、origin の読み取り先と違うリポジトリになり得る設定が在れば失敗します。
// リポジトリは「所有者/名前」で見比べ、ホストの違いは見ません。手元のパスは、場所の全体で見比べます。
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

	marks, err := valuesOf(output, "remote.origin.gh-resolved")
	if err != nil {
		return err
	}

	// 値の無い印を gh は読み飛ばすので、最後の 1 つだけでは、gh の選ぶ印は分からない。
	for _, mark := range marks {
		if chosen := strings.TrimSpace(mark); chosen != "" && chosen != "base" {
			return ErrMarked
		}
	}

	return inspectOriginURLs(output)
}

// valuesOf は、git の設定 key の値を、書かれた順に全部返す。値の無い設定は空の文字列になる。
func valuesOf(output Output, key string) ([]string, error) {
	settings, err := output("git", "config", "--null", "--list")
	if err != nil {
		return nil, err
	}

	values := make([]string, 0)

	for setting := range strings.SplitSeq(settings, "\x00") {
		if name, value, _ := strings.Cut(setting, "\n"); name == key {
			values = append(values, value)
		}
	}

	return values, nil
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

	target := strings.TrimSpace(fetchURL)

	for _, destination := range parseLines(pushURLs) {
		same, err := sameRepository(output, target, destination)
		if err != nil {
			return err
		}

		if !same {
			return ErrOriginSplit
		}
	}

	return nil
}

func originURLs(output Output, options ...string) (string, error) {
	return output("git", slices.Concat([]string{"remote", "get-url"}, options, []string{"origin"})...)
}

func sameRepository(output Output, a, b string) (bool, error) {
	pathA, localA := localPath(a)
	pathB, localB := localPath(b)

	switch {
	case localA != localB:
		return false, nil
	case localA:
		return samePlace(output, pathA, pathB)
	default:
		return strings.EqualFold(repositoryOf(a), repositoryOf(b)), nil
	}
}

// localPath は、remote の URL が手元のパスを指すなら、そのパスと true を返す。
func localPath(address string) (string, bool) {
	if path, found := strings.CutPrefix(address, "file://"); found {
		if decoded, err := url.PathUnescape(path); err == nil {
			path = decoded
		}

		return "/" + path, true
	}

	// git は、最初のコロンより前にスラッシュが在れば、手元のパスとして読む。
	head, _, found := strings.Cut(address, ":")

	return address, !found || strings.Contains(head, "/")
}

func samePlace(output Output, a, b string) (bool, error) {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		// git は、相対パスを作業ツリーの根から読む。
		root, err := output("git", "rev-parse", "--show-toplevel")
		if err != nil {
			return false, err
		}

		root = strings.TrimSuffix(root, "\n")

		if !filepath.IsAbs(a) {
			a = filepath.Join(root, a)
		}

		if !filepath.IsAbs(b) {
			b = filepath.Join(root, b)
		}
	}

	if filepath.Clean(a) == filepath.Clean(b) {
		return true, nil
	}

	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)

	return errA == nil && errB == nil && os.SameFile(infoA, infoB), nil
}

// repositoryOf は、remote の URL の「所有者/名前」を返す。同じリポジトリでも、ホストの書き方は接続の方式で変わる。
func repositoryOf(address string) string {
	path := strings.TrimSuffix(strings.TrimRight(address, "/"), ".git")
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == ':' })

	return strings.Join(parts[max(0, len(parts)-ownerAndName):], "/")
}

func parseLines(out string) []string {
	lines := make([]string, 0)

	for line := range strings.SplitSeq(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}

	return lines
}
