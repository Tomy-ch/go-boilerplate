package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// pageTemplate の引数は、順に、既定の言語、題、言語の切り替え、本文。
//
//nolint:lll // 配信する HTML をそのまま置く
const pageTemplate = `<!doctype html>
<html lang="%[1]s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%[2]s</title>
<style>body{font:1rem/1.6 system-ui,sans-serif;max-width:70rem;margin:auto;padding:1.5rem;color:#17212b}a{color:#0757a3}a:focus-visible{outline:3px solid #0757a3}section{scroll-margin-top:1rem}body>nav{display:flex;gap:1rem}body>section{margin-block:2rem 4rem}body>section>section{border-top:1px solid #bbb;padding-block:1rem}ul{columns:2;list-style:disc;padding-left:1.5rem}li{break-inside:avoid;margin-block:.3rem}small{color:#555}@media(max-width:40rem){ul{columns:1}}@media(prefers-color-scheme:dark){body{background:#17212b;color:#eee}a{color:#9ccaff}small{color:#bbb}}</style>
</head>
<body>
<nav aria-label="Language">%[3]s</nav>
%[4]s
<script>function route(){const match=location.hash.match(/^#\/?([a-z0-9-]+)(?:\/([a-z0-9-]+))?$/);if(!match)return;const group=match[1]==="get-started"?"setup":match[1];const lang="%[1]s";const id=match[2]?"section-"+lang+"-"+group+"-"+match[2]:"group-"+lang+"-"+group;document.getElementById(id)?.scrollIntoView()}addEventListener("hashchange",route);route()</script>
</body>
</html>
`

var (
	errInvalidLanguage   = xerrors.New("言語が en でも ja でもありません")
	errInvalidRepository = xerrors.New("リポジトリの名前が owner/name の形ではありません")
	errInvalidRevision   = xerrors.New("コミット ID が 40 桁の 16 進数ではありません")
	errInvalidSource     = xerrors.New("文書のパスが不正です")
	errInvalidReference  = xerrors.New("参考資料のパスが不正です")
	errUnknownOrigin     = xerrors.New("origin から GitHub のリポジトリを特定できません")

	repositoryName = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	commitID       = regexp.MustCompile(`^[\da-f]{40}$`)
	githubOrigin   = regexp.MustCompile(`github\.com[:/]([\w.-]+/[\w.-]+?)(?:\.git)?$`)

	htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	// url.QueryEscape は、パスにそのまま書ける記号まで変換し、空白を + にする。
	pathUnescaper = strings.NewReplacer("+", "%20", "%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*")
)

// indexRenderer は、目次を HTML にする。文書へのリンクは、repository の revision の時点を指す。
type indexRenderer struct {
	repository string
	revision   string
}

// generateIndex は、docs.json から静的な目次を作る。
func (t tool) generateIndex(ctx context.Context) error {
	portal := filepath.Join(t.docsDir(), portalDir)
	source := filepath.Join(portal, navigationFile)

	body, err := t.read(source)
	if err != nil {
		return err
	}

	nav, err := decodeNavigation(body)
	if err != nil {
		return xerrors.Wrap(err, source)
	}
	if !hasVisibleItems(nav) {
		return errNoDocuments
	}

	renderer, err := t.newIndexRenderer(ctx)
	if err != nil {
		return err
	}

	page, err := renderer.page(nav)
	if err != nil {
		return err
	}

	return t.write(filepath.Join(portal, indexFile), []byte(page))
}

// decodeNavigation は docs.json の中身を読む。language は、省くか en か ja でなければ errInvalidLanguage を返す。
func decodeNavigation(body []byte) (navigation, error) {
	var nav navigation
	if err := json.Unmarshal(body, &nav); err != nil {
		return navigation{}, xerrors.Wrap(err, "parse")
	}

	// string へ読むと、null と省略を区別できない。
	var written struct {
		Language json.RawMessage `json:"language"`
	}
	if err := json.Unmarshal(body, &written); err != nil {
		return navigation{}, xerrors.Wrap(err, "parse")
	}
	if string(written.Language) == "null" || !slices.Contains([]string{"", languageEnglish, languageJapanese}, nav.Language) {
		return navigation{}, xerrors.Wrap(errInvalidLanguage, string(written.Language))
	}

	return nav, nil
}

// newIndexRenderer は、リンク先のリポジトリとコミットを環境変数から決める。無ければ git に訊く。
func (t tool) newIndexRenderer(ctx context.Context) (indexRenderer, error) {
	repository, err := t.repository(ctx)
	if err != nil {
		return indexRenderer{}, err
	}
	if !repositoryName.MatchString(repository) {
		return indexRenderer{}, xerrors.Wrap(errInvalidRepository, repository)
	}

	revision := t.getenv("GITHUB_SHA")
	if revision == "" {
		if revision, err = t.git(ctx, "rev-parse", "HEAD"); err != nil {
			return indexRenderer{}, err
		}
	}
	if !commitID.MatchString(revision) {
		return indexRenderer{}, xerrors.Wrap(errInvalidRevision, revision)
	}

	return indexRenderer{repository: repository, revision: revision}, nil
}

func (t tool) repository(ctx context.Context) (string, error) {
	if repository := t.getenv("GITHUB_REPOSITORY"); repository != "" {
		return repository, nil
	}

	origin := t.getenv("GIT_ORIGIN_URL")
	if origin == "" {
		var err error
		if origin, err = t.git(ctx, "remote", "get-url", "origin"); err != nil {
			return "", err
		}
	}

	match := githubOrigin.FindStringSubmatch(origin)
	if match == nil {
		return "", errUnknownOrigin
	}

	return match[1], nil
}

func (t tool) git(ctx context.Context, args ...string) (string, error) {
	out, err := t.runner.Output(ctx, t.root, nil, "git", args)
	if err != nil {
		return "", xerrors.Wrap(err, "git "+strings.Join(args, " "))
	}

	return strings.TrimSpace(string(out)), nil
}

func (r indexRenderer) page(nav navigation) (string, error) {
	languages := languagesOf(nav)

	var links, sections strings.Builder
	for _, language := range languages {
		section, err := r.languageSection(nav, language)
		if err != nil {
			return "", err
		}
		sections.WriteString(section)
		links.WriteString(`<a href="#` + language + `">` + languageTitle(language) + "</a>")
	}

	return fmt.Sprintf(pageTemplate, languages[0], escapeHTML(nav.Title), links.String(), sections.String()), nil
}

func (r indexRenderer) languageSection(nav navigation, language string) (string, error) {
	var groups, references strings.Builder

	for _, group := range nav.Groups {
		rendered, err := r.group(group, language)
		if err != nil {
			return "", err
		}
		groups.WriteString(rendered)
	}
	for _, link := range nav.ReferenceLinks {
		href, err := r.href(link.Source, link.Path)
		if err != nil {
			return "", err
		}
		references.WriteString(`<li><a href="` + escapeHTML(href) + `">` + escapeHTML(link.Title) + "</a></li>")
	}

	heading := "参考資料"
	if language == languageEnglish {
		heading = "References"
	}

	return `<section id="` + language + `" lang="` + language + `"><h1>` + languageTitle(language) + "</h1>" + groups.String() +
		"<section><h2>" + heading + "</h2><ul>" + references.String() + "</ul></section></section>", nil
}

// group は group を HTML にする。language で見せる項目が 1 つも無ければ空を返す。
func (r indexRenderer) group(group docGroup, language string) (string, error) {
	var sections strings.Builder

	for _, section := range group.Sections {
		content, err := r.sectionContent(section, language)
		if err != nil {
			return "", err
		}
		if content == "" {
			continue
		}

		id := "section-" + language + "-" + group.Slug + "-" + section.Slug
		sections.WriteString(`<section id="` + escapeHTML(id) + `"><h3>` + escapeHTML(section.Title) + "</h3>" + content + "</section>")
	}
	if sections.Len() == 0 {
		return "", nil
	}

	return `<section id="group-` + language + "-" + escapeHTML(group.Slug) + `"><h2>` + escapeHTML(group.Title) + "</h2>" +
		sections.String() + "</section>", nil
}

func (r indexRenderer) sectionContent(section docSection, language string) (string, error) {
	items := visibleItems(section.Items, language)
	if len(items) == 0 {
		return "", nil
	}

	var content strings.Builder
	for _, subgroup := range section.Subgroups {
		entries := visibleItems(subgroup.Items, language)
		if len(entries) == 0 {
			continue
		}

		list, err := r.list(entries)
		if err != nil {
			return "", err
		}
		content.WriteString("<h4>" + escapeHTML(subgroup.Title) + "</h4>" + list)
	}
	if content.Len() > 0 {
		return content.String(), nil
	}

	return r.list(items)
}

func (r indexRenderer) list(items []docItem) (string, error) {
	var entries strings.Builder

	for _, item := range items {
		href, err := r.href(item.Source, item.Path)
		if err != nil {
			return "", err
		}

		label := ""
		if language := itemLanguage(item); language != languageAll {
			label = " <small>" + strings.ToUpper(language) + "</small>"
		}
		entries.WriteString(`<li><a href="` + escapeHTML(href) + `">` + escapeHTML(item.Name) + "</a>" + label + "</li>")
	}

	return "<ul>" + entries.String() + "</ul>", nil
}

// href は、文書なら GitHub 上の正本へ、それ以外なら同じサイトの location へのリンク先を返す。
func (r indexRenderer) href(source, location string) (string, error) {
	if !strings.HasSuffix(source, markdownSuffix) {
		return referenceURL(location)
	}

	parts := strings.Split(source, "/")
	if slices.ContainsFunc(parts, isUnsafePart) {
		return "", xerrors.Wrap(errInvalidSource, source)
	}

	return "https://github.com/" + r.repository + "/blob/" + r.revision + "/" + encodePath(parts), nil
}

func referenceURL(location string) (string, error) {
	inside, found := strings.CutPrefix(location, "../")
	parts := strings.Split(inside, "/")
	if !found || slices.ContainsFunc(parts, isUnsafePart) || !strings.HasSuffix(location, htmlSuffix) {
		return "", xerrors.Wrap(errInvalidReference, location)
	}

	return "../" + encodePath(parts), nil
}

// isUnsafePart は、パスの 1 区切りが、別の場所を指すか、URL に書けない文字を含むかを返す。
func isUnsafePart(part string) bool {
	return part == "" || part == "." || part == ".." ||
		strings.ContainsFunc(part, func(r rune) bool { return r == '\\' || r < ' ' })
}

func encodePath(parts []string) string {
	encoded := make([]string, 0, len(parts))
	for _, part := range parts {
		encoded = append(encoded, pathUnescaper.Replace(url.QueryEscape(part)))
	}

	return strings.Join(encoded, "/")
}

func escapeHTML(value string) string {
	return htmlEscaper.Replace(value)
}

// languagesOf は、目次を作る言語を返す。言語の指定が無ければ英語で、日本語の項目があれば日本語も加える。
func languagesOf(nav navigation) []string {
	if nav.Language != "" {
		return []string{nav.Language}
	}

	for _, group := range nav.Groups {
		for _, section := range group.Sections {
			if slices.ContainsFunc(section.Items, func(item docItem) bool { return item.Lang == languageJapanese }) {
				return []string{languageEnglish, languageJapanese}
			}
		}
	}

	return []string{languageEnglish}
}

// hasVisibleItems は、目次を作る言語のどれかで見せる項目が、group の中に 1 つでもあるかを返す。
func hasVisibleItems(nav navigation) bool {
	for _, language := range languagesOf(nav) {
		for _, group := range nav.Groups {
			if slices.ContainsFunc(group.Sections, func(section docSection) bool {
				return len(visibleItems(section.Items, language)) > 0
			}) {
				return true
			}
		}
	}

	return false
}

func languageTitle(language string) string {
	if language == languageEnglish {
		return "English"
	}

	return "日本語"
}

func itemLanguage(item docItem) string {
	return cmp.Or(item.Lang, languageAll)
}

func visibleItems(items []docItem, language string) []docItem {
	var visible []docItem
	for _, item := range items {
		if shown := itemLanguage(item); shown == language || shown == languageAll {
			visible = append(visible, item)
		}
	}

	return visible
}
