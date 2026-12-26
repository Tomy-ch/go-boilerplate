// Package origin は、checkout の origin から、GitHub のリポジトリを決めます。
package origin

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// remedy は、書き換えを通さないと読めない origin の直し方です。
const remedy = "git remote set-url origin <URL> で、github.com などの実際のホスト名を使った URL にしてください。"

var (
	errMissing    = xerrors.New("この checkout に origin がありません。")
	errRepository = xerrors.New("origin の URL から GitHub のリポジトリを読み取れません。" + remedy)
	errHost       = xerrors.New("origin のホスト名を読み取れません。")
	errAlias      = xerrors.New("origin のホストが、SSH の別名か url.insteadOf の短縮形に見えます。" + remedy)
	errUnverified = xerrors.New("origin を gh で確認できません。認証と接続、origin のホスト名が SSH の別名でないかを確認してください。")
	errView       = xerrors.New("gh の答えから、リポジトリの URL を読み取れません。")
)

var (
	scpPattern  = regexp.MustCompile(`^(?:[^@/:\s]+@)?([^@/:\s]+):(\S+)$`)
	pathPattern = regexp.MustCompile(`^/([\w.-]+)/([\w.-]+?)(?:\.git)?/?$`)
	hostPattern = regexp.MustCompile(`^[A-Za-z\d][A-Za-z\d.-]*$`)
)

// Command は、決まったコマンドに引数を渡して実行し、標準出力を返します。
type Command func(args ...string) (string, error)

// Parse は、remote の URL を host/owner/name にします。受け付けるのは ssh、scp の書き方、既定のポートの https です。
// ホストは小文字にして ssh.github.com は github.com に直し、点の無いホストは SSH の別名とみなして拒みます。
// エラーに URL は含めません。
func Parse(remote string) (string, error) {
	u, err := parseURL(strings.TrimSpace(remote))
	if err != nil || !isWebOrSSH(u) || u.RawQuery != "" || u.Fragment != "" {
		return "", errRepository
	}

	parts := pathPattern.FindStringSubmatch(u.EscapedPath())
	if parts == nil || parts[2] == ".git" || slices.Contains(parts, ".") || slices.Contains(parts, "..") {
		return "", errRepository
	}

	host := strings.ToLower(u.Hostname())

	switch {
	case !hostPattern.MatchString(host):
		return "", errHost
	case !strings.Contains(host, "."):
		return "", errAlias
	case host == "ssh.github.com":
		host = "github.com"
	}

	return host + "/" + parts[1] + "/" + parts[2], nil
}

// Read は、origin を host/owner/name で返します。リポジトリ自身の設定に書かれた URL を読むので、ほかの設定にある
// url.insteadOf の書き換えでは変わりません。URL が複数あれば、最初のものです。
func Read(git Command) (string, error) {
	remotes, err := git("config", "--local", "--get-all", "remote.origin.url")
	if err != nil {
		return "", errMissing
	}

	remote, _, _ := strings.Cut(remotes, "\n")

	return Parse(remote)
}

// View は、origin のリポジトリの、GitHub 上のいまの URL を返します。
func View(git, gh Command) (*url.URL, error) {
	target, err := Read(git)
	if err != nil {
		return nil, err
	}

	out, err := gh("repo", "view", target, "--json", "url")
	if err != nil {
		return nil, xerrors.Wrap(errUnverified, target)
	}

	var view struct {
		URL string `json:"url"`
	}

	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return nil, xerrors.Wrap(errView, err.Error())
	}

	u, err := url.Parse(view.URL)
	if err != nil || u.Host == "" {
		return nil, errView
	}

	return u, nil
}

func parseURL(remote string) (*url.URL, error) {
	if m := scpPattern.FindStringSubmatch(remote); m != nil && !strings.HasPrefix(m[2], "//") {
		remote = "ssh://" + m[1] + "/" + strings.TrimPrefix(m[2], "/")
	}

	return url.Parse(remote)
}

func isWebOrSSH(u *url.URL) bool {
	return u.Scheme == "ssh" || (u.Scheme == "https" && (u.Port() == "" || u.Port() == "443"))
}
