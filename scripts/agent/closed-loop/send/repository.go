package send

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var errRepository = xerrors.New("送出先リポジトリの URL が不正です")

var repositoryPathPattern = regexp.MustCompile(`^/[\w.-]+/[\w.-]+$`)

// repository は、送出先のリポジトリです。
type repository struct {
	// url は、https://host/owner/name です。
	url  string
	host string
	// slug は、owner/name です。
	slug string
}

func parseRepository(u *url.URL) (repository, error) {
	if u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		!repositoryPathPattern.MatchString(u.EscapedPath()) {
		return repository{}, errRepository
	}

	return repository{url: "https://" + u.Host + u.Path, host: u.Hostname(), slug: strings.TrimPrefix(u.Path, "/")}, nil
}

// name は、gh の --repo に渡す host/owner/name です。
func (r repository) name() string {
	return r.host + "/" + r.slug
}

// created は、作成の応答 output から、このリポジトリの Issue の番号を取り出します。
func (r repository) created(output string) (int, bool) {
	suffix, found := strings.CutPrefix(output, r.url+"/issues/")

	number, err := strconv.Atoi(suffix)

	return number, found && err == nil && validNumber(number) && strconv.Itoa(number) == suffix
}
