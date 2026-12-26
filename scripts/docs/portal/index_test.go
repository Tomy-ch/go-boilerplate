package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_exec "go-boilerplate/pkg/exec/mock"
	"go-boilerplate/pkg/xerrors"
)

const (
	revision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	blobURL  = "https://github.com/owner/project/blob/" + revision + "/"

	// navigationJSON は、文書 1 つだけの目次のデータ。
	navigationJSON = `{"title": "Docs", "groups": [{"title": "G", "slug": "g", "sections": [
		{"id": "a", "slug": "a", "title": "A", "items": [{"name": "Guide", "source": "README.md"}]}]}]}`

	// requireNodeEnv を立てた実行では、node が無いときに飛ばさず落とす。
	requireNodeEnv = "REQUIRE_NODE"

	// routeScript は、目次の script を、id の一覧だけを持つ文書の上で動かし、表示した id を書き出す。
	// 1 つ目の hash でページを開き、残りの hash へ順に移る。
	routeScript = `const [script, ids, ...hashes] = process.argv.slice(1);
const visited = [];
const listeners = {};
const location = { hash: hashes.shift() };
require("node:vm").runInNewContext(script, {
  location,
  addEventListener: (type, listener) => { listeners[type] = listener; },
  document: { getElementById: (id) => JSON.parse(ids).includes(id) ? { scrollIntoView: () => visited.push(id) } : null },
});
for (const hash of hashes) {
  location.hash = hash;
  listeners.hashchange();
}
console.log(JSON.stringify(visited));`
)

var (
	errGit = xerrors.New("git を動かせません")

	testRenderer = indexRenderer{repository: "owner/project", revision: revision}
	githubEnv    = map[string]string{"GITHUB_REPOSITORY": "owner/project", "GITHUB_SHA": revision}

	unsafeItem = docItem{Name: "Secret", Source: "../secret.md"}
	idPattern  = regexp.MustCompile(` id="([^"]+)"`)
)

// guideItem は、英語と日本語のどちらにも出る文書。
func guideItem() docItem {
	return docItem{Name: "Guide", Source: "README.md"}
}

func navigationOf(items ...docItem) navigation {
	return navigation{Title: "Documentation", Groups: []docGroup{{
		Title: "Start", Slug: "start", Sections: []docSection{{ID: "guide", Slug: "guide", Title: "Guide", Items: items}},
	}}}
}

// visitedBy は、html の script が hashes を順に受けて表示した id を返す。node が無ければ、そのテストを飛ばす。
func visitedBy(t *testing.T, html string, hashes ...string) []string {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil && os.Getenv(requireNodeEnv) == "" {
		t.Skip("目次の script を動かす node が無い")
	}
	require.NoError(t, err)

	_, rest, found := strings.Cut(html, "<script>")
	require.True(t, found)
	script, _, found := strings.Cut(rest, "</script>")
	require.True(t, found)

	matches := idPattern.FindAllStringSubmatch(html, -1)
	ids := make([]string, 0, len(matches))
	for _, match := range matches {
		ids = append(ids, match[1])
	}
	encoded, err := json.Marshal(ids)
	require.NoError(t, err)

	args := append([]string{"-e", routeScript, "--", script, string(encoded)}, hashes...)
	out, err := exec.CommandContext(context.Background(), node, args...).Output() //nolint:gosec // G204: 引数はテストの中で決めた値のみ
	require.NoError(t, err)

	var visited []string
	require.NoError(t, json.Unmarshal(out, &visited))

	return visited
}

// newGitTool は、git の呼び出し 1 回に out と err を返す tool を返す。
func newGitTool(t *testing.T, env map[string]string, args []string, out string, err error) tool {
	t.Helper()

	tl := newTool(t, nil, env)
	runner := mock_exec.NewMockRunner(gomock.NewController(t))
	runner.EXPECT().Output(gomock.Any(), tl.root, nil, "git", args).Return([]byte(out), err)
	tl.runner = runner

	return tl
}

func Test_tool_generateIndex(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("docs.json から目次のページを作る", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": navigationJSON}, githubEnv)

			require.NoError(t, tl.generateIndex(context.Background()))
			assert.Contains(t, contentOf(t, tl, "docs/portal/index.html"), `<a href="`+blobURL+`README.md">Guide</a>`)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("docs.json が無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, newTool(t, nil, githubEnv).generateIndex(context.Background()), os.ErrNotExist)
		})

		t.Run("docs.json を読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": "{"}, githubEnv)

			err := tl.generateIndex(context.Background())

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
			require.ErrorContains(t, err, "docs/portal/docs.json: parse")
		})

		t.Run("載せる文書が 0 件なら、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": "{}"}, githubEnv)

			require.ErrorIs(t, tl.generateIndex(context.Background()), errNoDocuments)
			assert.NoFileExists(t, tl.path("docs/portal/index.html"))
		})

		t.Run("リンク先のリポジトリを決められなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": navigationJSON}, map[string]string{"GITHUB_REPOSITORY": "owner"})

			require.ErrorIs(t, tl.generateIndex(context.Background()), errInvalidRepository)
		})

		t.Run("文書のパスが不正なら、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			body := strings.ReplaceAll(navigationJSON, "README.md", "../README.md")
			tl := newTool(t, map[string]string{"docs/portal/docs.json": body}, githubEnv)

			require.ErrorIs(t, tl.generateIndex(context.Background()), errInvalidSource)
			assert.NoFileExists(t, tl.path("docs/portal/index.html"))
		})

		t.Run("group があっても見せる文書が 0 件なら、書かずに失敗する", func(t *testing.T) {
			t.Parallel()

			body := `{"groups": [{"slug": "g", "sections": [{"slug": "a", "items": []}]}]}`
			tl := newTool(t, map[string]string{"docs/portal/docs.json": body}, githubEnv)

			require.ErrorIs(t, tl.generateIndex(context.Background()), errNoDocuments)
			assert.NoFileExists(t, tl.path("docs/portal/index.html"))
		})

		t.Run("言語が en でも ja でもなければ、前の目次を残して失敗する", func(t *testing.T) {
			t.Parallel()

			body := strings.Replace(navigationJSON, `"title"`, `"language": "en\"><script>", "title"`, 1)
			tl := newTool(t, map[string]string{"docs/portal/docs.json": body, "docs/portal/index.html": "old"}, githubEnv)

			require.ErrorIs(t, tl.generateIndex(context.Background()), errInvalidLanguage)
			assert.Equal(t, "old", contentOf(t, tl, "docs/portal/index.html"))
		})

		t.Run("言語が null なら、省略と見なさず、前の目次を残して失敗する", func(t *testing.T) {
			t.Parallel()

			body := strings.Replace(navigationJSON, `"title"`, `"language": null, "title"`, 1)
			tl := newTool(t, map[string]string{"docs/portal/docs.json": body, "docs/portal/index.html": "old"}, githubEnv)

			require.ErrorIs(t, tl.generateIndex(context.Background()), errInvalidLanguage)
			assert.Equal(t, "old", contentOf(t, tl, "docs/portal/index.html"))
		})

		t.Run("目次を書けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newTool(t, map[string]string{"docs/portal/docs.json": navigationJSON}, githubEnv)
			makeDir(t, tl, "docs/portal/index.html")

			require.ErrorIs(t, tl.generateIndex(context.Background()), syscall.EISDIR)
		})
	})
}

func Test_tool_newIndexRenderer(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("環境変数の値を使う", func(t *testing.T) {
			t.Parallel()

			renderer, err := newTool(t, nil, githubEnv).newIndexRenderer(context.Background())

			require.NoError(t, err)
			assert.Equal(t, testRenderer, renderer)
		})

		t.Run("コミットの指定が無ければ git に訊く", func(t *testing.T) {
			t.Parallel()

			tl := newGitTool(t, map[string]string{"GITHUB_REPOSITORY": "owner/project"}, []string{"rev-parse", "HEAD"}, revision+"\n", nil)

			renderer, err := tl.newIndexRenderer(context.Background())

			require.NoError(t, err)
			assert.Equal(t, testRenderer, renderer)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリを特定できなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, map[string]string{"GIT_ORIGIN_URL": "/srv/git"}).newIndexRenderer(context.Background())

			require.ErrorIs(t, err, errUnknownOrigin)
		})

		t.Run("リポジトリの名前が不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, map[string]string{"GITHUB_REPOSITORY": "owner"}).newIndexRenderer(context.Background())

			require.ErrorIs(t, err, errInvalidRepository)
		})

		t.Run("コミット ID が不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			env := map[string]string{"GITHUB_REPOSITORY": "owner/project", "GITHUB_SHA": "latest"}

			_, err := newTool(t, nil, env).newIndexRenderer(context.Background())

			require.ErrorIs(t, err, errInvalidRevision)
		})

		t.Run("git に訊けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			tl := newGitTool(t, map[string]string{"GITHUB_REPOSITORY": "owner/project"}, []string{"rev-parse", "HEAD"}, "", errGit)

			_, err := tl.newIndexRenderer(context.Background())

			require.ErrorIs(t, err, errGit)
		})
	})
}

func Test_tool_repository(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GITHUB_REPOSITORY を優先する", func(t *testing.T) {
			t.Parallel()

			env := map[string]string{"GITHUB_REPOSITORY": "owner/project", "GIT_ORIGIN_URL": "https://github.com/other/name"}

			repository, err := newTool(t, nil, env).repository(context.Background())

			require.NoError(t, err)
			assert.Equal(t, "owner/project", repository)
		})

		t.Run("origin の URL から取り出す", func(t *testing.T) {
			t.Parallel()

			https, err := newTool(t, nil, map[string]string{"GIT_ORIGIN_URL": "https://github.com/owner/project"}).repository(context.Background())
			require.NoError(t, err)
			ssh, err := newTool(t, nil, map[string]string{"GIT_ORIGIN_URL": "git@github.com:owner/project.git"}).repository(context.Background())
			require.NoError(t, err)

			assert.Equal(t, "owner/project", https)
			assert.Equal(t, "owner/project", ssh)
		})

		t.Run("環境変数が無ければ git に訊く", func(t *testing.T) {
			t.Parallel()

			tl := newGitTool(t, nil, []string{"remote", "get-url", "origin"}, "git@github.com:owner/project.git\n", nil)

			repository, err := tl.repository(context.Background())

			require.NoError(t, err)
			assert.Equal(t, "owner/project", repository)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("git に訊けなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGitTool(t, nil, []string{"remote", "get-url", "origin"}, "", errGit).repository(context.Background())

			require.ErrorIs(t, err, errGit)
		})

		t.Run("GitHub の URL でなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newTool(t, nil, map[string]string{"GIT_ORIGIN_URL": "https://example.com/owner/project"}).repository(context.Background())

			require.ErrorIs(t, err, errUnknownOrigin)
		})
	})
}

func Test_tool_git(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("前後の空白を除いた出力を返す", func(t *testing.T) {
			t.Parallel()

			out, err := newGitTool(t, nil, []string{"rev-parse", "HEAD"}, " abc\n", nil).git(context.Background(), "rev-parse", "HEAD")

			require.NoError(t, err)
			assert.Equal(t, "abc", out)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗すれば、呼んだ引数を添えて失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newGitTool(t, nil, []string{"rev-parse", "HEAD"}, "", errGit).git(context.Background(), "rev-parse", "HEAD")

			require.ErrorIs(t, err, errGit)
			require.ErrorContains(t, err, "git rev-parse HEAD")
		})
	})
}

func Test_indexRenderer_page(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語ごとの目次と、その切り替えを並べる", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.page(
				navigationOf(docItem{Name: "Guide", Lang: "en", Source: "README.md"}, docItem{Name: "案内", Lang: "ja", Source: "docs/annai.md"}),
			)

			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(html, "<!doctype html>\n<html lang=\"en\">"))
			assert.Contains(t, html, `<nav aria-label="Language"><a href="#en">English</a><a href="#ja">日本語</a></nav>`)
			assert.Contains(t, html, `<section id="section-en-start-guide"><h3>Guide</h3><ul><li><a href="`+blobURL+`README.md">Guide</a>`)
			assert.Contains(t, html, `<section id="section-ja-start-guide"><h3>Guide</h3><ul><li><a href="`+blobURL+`docs/annai.md">案内</a>`)
		})

		t.Run("言語メタデータのない文書も単一の目次へ表示する", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.page(navigationOf(guideItem()))

			require.NoError(t, err)
			assert.Contains(t, html, `href="#en"`)
			assert.NotContains(t, html, `href="#ja"`)
			assert.NotContains(t, html, `id="ja"`)
			assert.Contains(t, html, blobURL+"README.md")
		})

		t.Run("日本語のみの文書を日本語の目次へ表示する", func(t *testing.T) {
			t.Parallel()

			nav := navigationOf(docItem{Name: "概要", Source: "README.md"})
			nav.Language = "ja"

			html, err := testRenderer.page(nav)

			require.NoError(t, err)
			assert.Contains(t, html, `<html lang="ja">`)
			assert.NotContains(t, html, `id="en"`)
			assert.Contains(t, html, `<section id="section-ja-start-guide"><h3>Guide</h3><ul><li><a href="`+blobURL+`README.md">概要</a>`)
		})

		t.Run("題をエスケープする", func(t *testing.T) {
			t.Parallel()

			nav := navigationOf(guideItem())
			nav.Title = "A<B"

			html, err := testRenderer.page(nav)

			require.NoError(t, err)
			assert.Contains(t, html, "<title>A&lt;B</title>")
		})

		t.Run("旧セットアップ URL から生成された概要セクションに移動する", func(t *testing.T) {
			t.Parallel()

			nav := navigation{Groups: []docGroup{{Title: "Setup", Slug: "setup", Sections: []docSection{{
				ID: "overview", Slug: "overview", Title: "Overview", Items: []docItem{guideItem()},
			}}}}}
			html, err := testRenderer.page(nav)
			require.NoError(t, err)

			assert.Equal(t, []string{"section-en-setup-overview"}, visitedBy(t, html, "#/get-started/overview"))
		})

		t.Run("スラッシュのない旧グループ URL を解決する", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.page(navigationOf(guideItem()))
			require.NoError(t, err)

			assert.Equal(t, []string{"group-en-start"}, visitedBy(t, html, "#start"))
		})

		t.Run("開いた後に hash が変わっても、その場所に移動する", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.page(navigationOf(guideItem()))
			require.NoError(t, err)

			assert.Equal(t, []string{"section-en-start-guide", "group-en-start"}, visitedBy(t, html, "", "#/start/guide", "#start"))
		})

		t.Run("形の違う hash や、該当する場所の無い hash では移動しない", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.page(navigationOf(guideItem()))
			require.NoError(t, err)

			assert.Empty(t, visitedBy(t, html, "#/start/guide/more", "#START", "#missing"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := testRenderer.page(navigationOf(unsafeItem))

			require.ErrorIs(t, err, errInvalidSource)
		})
	})
}

func Test_decodeNavigation(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語を読む", func(t *testing.T) {
			t.Parallel()

			nav, err := decodeNavigation([]byte(`{"language": "ja", "title": "T"}`))

			require.NoError(t, err)
			assert.Equal(t, navigation{Language: "ja", Title: "T"}, nav)
		})

		t.Run("言語を省けば、空のまま返す", func(t *testing.T) {
			t.Parallel()

			nav, err := decodeNavigation([]byte(`{"title": "T"}`))

			require.NoError(t, err)
			assert.Equal(t, navigation{Title: "T"}, nav)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("JSON として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := decodeNavigation([]byte("{"))

			var syntax *json.SyntaxError
			require.ErrorAs(t, err, &syntax)
		})

		t.Run("en でも ja でもない言語を拒む", func(t *testing.T) {
			t.Parallel()

			_, err := decodeNavigation([]byte(`{"language": "fr"}`))

			require.ErrorIs(t, err, errInvalidLanguage)
			require.ErrorContains(t, err, `"fr"`)
		})

		t.Run("null を、省略と見なさず拒む", func(t *testing.T) {
			t.Parallel()

			_, err := decodeNavigation([]byte(`{"language": null}`))

			require.ErrorIs(t, err, errInvalidLanguage)
		})

		t.Run("言語が 2 回書かれていれば、どちらも正しい値でも拒む", func(t *testing.T) {
			t.Parallel()

			_, err := decodeNavigation([]byte(`{"language": "en", "language": "ja"}`))

			require.ErrorIs(t, err, errInvalidLanguage)
		})
	})
}

func Test_indexRenderer_languageSection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("group の後ろに参考資料を並べる", func(t *testing.T) {
			t.Parallel()

			nav := navigationOf(guideItem())
			nav.ReferenceLinks = []referenceLink{{Title: "Open<API>", Path: "../openapi/index.html", Source: "docs/openapi/index.html"}}

			html, err := testRenderer.languageSection(nav, "en")

			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(html, `<section id="en" lang="en"><h1>English</h1><section id="group-en-start">`))
			assert.True(
				t,
				strings.HasSuffix(
					html,
					`<h2>References</h2><ul><li><a href="../openapi/index.html">Open&lt;API&gt;</a></li></ul></section></section>`,
				),
			)
		})

		t.Run("日本語の目次では、参考資料の見出しも日本語にする", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.languageSection(navigation{}, "ja")

			require.NoError(t, err)
			assert.Equal(t, `<section id="ja" lang="ja"><h1>日本語</h1><section><h2>参考資料</h2><ul></ul></section></section>`, html)
		})

		t.Run("Markdown の参照リンクも正本へ向ける", func(t *testing.T) {
			t.Parallel()

			nav := navigation{ReferenceLinks: []referenceLink{{Title: "Guide", Path: "./guides/guide.md", Source: "README.md"}}}

			html, err := testRenderer.languageSection(nav, "en")

			require.NoError(t, err)
			assert.Contains(t, html, `<a href="`+blobURL+`README.md">Guide</a>`)
			assert.NotContains(t, html, "./guides/guide.md")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := testRenderer.languageSection(navigationOf(unsafeItem), "en")

			require.ErrorIs(t, err, errInvalidSource)
		})

		t.Run("参考資料のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			nav := navigation{ReferenceLinks: []referenceLink{{Path: "javascript:alert(1)", Source: "docs/openapi/index.html"}}}

			_, err := testRenderer.languageSection(nav, "en")

			require.ErrorIs(t, err, errInvalidReference)
		})
	})
}

func Test_indexRenderer_group(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見出しをエスケープし、中身のある section だけを並べる", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.group(docGroup{Title: "<script>", Slug: "start", Sections: []docSection{
				{Slug: "empty", Title: "Empty"}, {Slug: "guide", Title: "A&B", Items: []docItem{guideItem()}},
			}}, "en")

			require.NoError(t, err)
			assert.True(
				t,
				strings.HasPrefix(html, `<section id="group-en-start"><h2>&lt;script&gt;</h2><section id="section-en-start-guide"><h3>A&amp;B</h3>`),
			)
			assert.NotContains(t, html, "Empty")
		})

		t.Run("見せる項目が 1 つも無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.group(docGroup{Slug: "empty", Sections: []docSection{{Slug: "empty"}}}, "en")

			require.NoError(t, err)
			assert.Empty(t, html)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := testRenderer.group(docGroup{Sections: []docSection{{Items: []docItem{unsafeItem}}}}, "en")

			require.ErrorIs(t, err, errInvalidSource)
		})
	})
}

func Test_indexRenderer_sectionContent(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小見出しの順に並べ、項目の無い小見出しを省く", func(t *testing.T) {
			t.Parallel()

			section := docSection{Items: []docItem{guideItem()}, Subgroups: []docSubgroup{
				{Title: "Unused"}, {Title: "Second", Items: []docItem{guideItem()}}, {Title: "First", Items: []docItem{guideItem()}},
			}}

			html, err := testRenderer.sectionContent(section, "en")

			require.NoError(t, err)
			link := `<ul><li><a href="` + blobURL + `README.md">Guide</a></li></ul>`
			assert.Equal(t, "<h4>Second</h4>"+link+"<h4>First</h4>"+link, html)
		})

		t.Run("小見出しがどれも空なら、項目をそのまま並べる", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.sectionContent(docSection{Items: []docItem{guideItem()}, Subgroups: []docSubgroup{{Title: "Unused"}}}, "en")

			require.NoError(t, err)
			assert.Equal(t, `<ul><li><a href="`+blobURL+`README.md">Guide</a></li></ul>`, html)
		})

		t.Run("見せる項目が無ければ空を返す", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.sectionContent(docSection{Items: []docItem{{Lang: "ja"}}}, "en")

			require.NoError(t, err)
			assert.Empty(t, html)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小見出しの中の文書のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			section := docSection{Items: []docItem{guideItem()}, Subgroups: []docSubgroup{{Items: []docItem{unsafeItem}}}}

			_, err := testRenderer.sectionContent(section, "en")

			require.ErrorIs(t, err, errInvalidSource)
		})
	})
}

func Test_indexRenderer_list(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("名前をエスケープし、言語のある項目には言語を添える", func(t *testing.T) {
			t.Parallel()

			html, err := testRenderer.list([]docItem{{Name: "A<B", Lang: "ja", Source: "a.md"}, {Name: "All", Lang: "all", Source: "b.md"}})

			require.NoError(t, err)
			assert.Equal(
				t,
				`<ul><li><a href="`+blobURL+`a.md">A&lt;B</a> <small>JA</small></li><li><a href="`+blobURL+`b.md">All</a></li></ul>`,
				html,
			)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文書のパスが不正なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := testRenderer.list([]docItem{unsafeItem})

			require.ErrorIs(t, err, errInvalidSource)
		})
	})
}

func Test_indexRenderer_href(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Markdown は GitHub 上の正本を指す", func(t *testing.T) {
			t.Parallel()

			href, err := testRenderer.href("docs/設計.md", "../design/x.md")

			require.NoError(t, err)
			assert.Equal(t, blobURL+"docs/%E8%A8%AD%E8%A8%88.md", href)
		})

		t.Run("生成済みのリファレンスは同じサイトの中を指す", func(t *testing.T) {
			t.Parallel()

			href, err := testRenderer.href("docs/openapi/index.html", "../openapi/index.html")

			require.NoError(t, err)
			assert.Equal(t, "../openapi/index.html", href)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リポジトリの外を指す文書なら失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := testRenderer.href("../secret.md", "")

			require.ErrorIs(t, err, errInvalidSource)
		})
	})
}

func Test_referenceURL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サイトの中の HTML を指す", func(t *testing.T) {
			t.Parallel()

			href, err := referenceURL("../db schema/index.html")

			require.NoError(t, err)
			assert.Equal(t, "../db%20schema/index.html", href)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("サイトの中でない URL を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := referenceURL("javascript:alert(1)")

			require.ErrorIs(t, err, errInvalidReference)
		})

		t.Run("参照パスの越境を拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := referenceURL("../../other.html")

			require.ErrorIs(t, err, errInvalidReference)
		})

		t.Run("HTML でなければ拒否する", func(t *testing.T) {
			t.Parallel()

			_, err := referenceURL("../openapi/spec.yaml")

			require.ErrorIs(t, err, errInvalidReference)
		})
	})
}

func Test_isUnsafePart(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ふつうの名前は通す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, isUnsafePart("設計.md"))
			assert.False(t, isUnsafePart("...md"))
		})

		t.Run("別の場所を指すか、URL に書けない文字を含めば拒む", func(t *testing.T) {
			t.Parallel()

			assert.True(t, isUnsafePart(""))
			assert.True(t, isUnsafePart("."))
			assert.True(t, isUnsafePart(".."))
			assert.True(t, isUnsafePart(`a\b`))
			assert.True(t, isUnsafePart("a\nb"))
		})
	})
}

func Test_encodePath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("区切りを残し、パスにそのまま書ける記号は変換しない", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a%20b/%E8%A8%AD/(x)!'*~", encodePath([]string{"a b", "設", "(x)!'*~"}))
		})

		t.Run("記号の + と % は変換する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "a%2Bb%25", encodePath([]string{"a+b%"}))
		})
	})
}

func Test_escapeHTML(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("HTML で意味を持つ記号を変換する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "&lt;a href=&quot;x&quot;&gt;&amp;&#39;", escapeHTML(`<a href="x">&'`))
		})
	})
}

func Test_languagesOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("指定があれば、その言語だけにする", func(t *testing.T) {
			t.Parallel()

			nav := navigationOf(docItem{Lang: "ja"})
			nav.Language = "en"

			assert.Equal(t, []string{"en"}, languagesOf(nav))
		})

		t.Run("日本語の項目があれば、英語と日本語にする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"en", "ja"}, languagesOf(navigationOf(docItem{Lang: "en"}, docItem{Lang: "ja"})))
		})

		t.Run("日本語の項目が無ければ、英語だけにする", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"en"}, languagesOf(navigationOf(guideItem())))
		})
	})
}

func Test_hasVisibleItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見せる項目があれば true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasVisibleItems(navigationOf(guideItem())))
		})

		t.Run("日本語の項目だけでも true を返す", func(t *testing.T) {
			t.Parallel()

			assert.True(t, hasVisibleItems(navigationOf(docItem{Lang: "ja"})))
		})

		t.Run("group が無いか、section が空なら false を返す", func(t *testing.T) {
			t.Parallel()

			assert.False(t, hasVisibleItems(navigation{}))
			assert.False(t, hasVisibleItems(navigationOf()))
		})

		t.Run("目次を作る言語の項目が無ければ false を返す", func(t *testing.T) {
			t.Parallel()

			nav := navigationOf(docItem{Lang: "ja"})
			nav.Language = "en"

			assert.False(t, hasVisibleItems(nav))
		})
	})
}

func Test_languageTitle(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語の見出しを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "English", languageTitle("en"))
			assert.Equal(t, "日本語", languageTitle("ja"))
		})
	})
}

func Test_itemLanguage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("言語が無ければ、共通として扱う", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "ja", itemLanguage(docItem{Lang: "ja"}))
			assert.Equal(t, "all", itemLanguage(docItem{}))
		})
	})
}

func Test_visibleItems(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("その言語の項目と、共通の項目を返す", func(t *testing.T) {
			t.Parallel()

			items := []docItem{{Name: "1", Lang: "en"}, {Name: "2", Lang: "ja"}, {Name: "3", Lang: "all"}, {Name: "4"}}

			assert.Equal(t, []string{"1", "3", "4"}, itemNames(visibleItems(items, "en")))
		})
	})
}
