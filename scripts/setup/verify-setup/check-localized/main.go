// Package main は、名前の置き換えの後に、古い名前が残らず、対になる値が揃っていることを確かめる。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/cliargs"
	"go-boilerplate/scripts/setup/lib/gitcommit"
	"go-boilerplate/scripts/setup/lib/validate"
)

const (
	upstreamName = "go-" + "boilerplate"

	setupDir        = "scripts/setup/"
	mockConfig      = "docker/mock-auth-server/config.json"
	runtimeCheck    = ".codex/scripts/runtime-check.sh"
	dastWorkflow    = ".github/workflows/zap-api-scan.yaml"
	sonarWorkflow   = ".github/workflows/sonarqube.yaml"
	sonarProperties = "sonar-project.properties"
	clientID        = "client_id="
)

var (
	errMismatch = xerrors.New("置き換えの結果が揃っていません")
	errNoEnv    = xerrors.New("環境変数が必要です")
	errShape    = xerrors.New("設定の形が違います")
)

type identity struct {
	module     string
	repository string
	app        string
}

type checker struct {
	root     *os.Root
	want     identity
	failures []string
}

func main() {
	os.Exit(cliargs.Main(newTool(os.Getenv), os.Args[1:], os.Stdout, os.Stderr))
}

func newTool(getenv func(name string) string) cliargs.Tool {
	return func(root string, args []string, stdout, _ io.Writer) error {
		if len(args) > 0 {
			return xerrors.Wrap(cliargs.ErrCount, "引数は受け取りません")
		}

		want := identity{module: getenv("MODULE"), repository: getenv("REPOSITORY"), app: getenv("APP_NAME")}
		if slices.Contains([]string{want.module, want.repository, want.app}, "") {
			return xerrors.Wrap(errNoEnv, "MODULE、REPOSITORY、APP_NAME")
		}

		if err := validate.Repository(want.repository); err != nil {
			return err
		}

		failures, err := check(context.Background(), root, want)
		if err != nil {
			return err
		}

		if len(failures) > 0 {
			_, err := fmt.Fprintf(stdout, "FAIL: %s\n", strings.Join(failures, "\nFAIL: "))

			return xerrors.Join(errMismatch, err)
		}

		_, err = fmt.Fprintln(stdout, "localized values: OK")

		return xerrors.Wrap(err, "結果を書き出せません")
	}
}

func check(ctx context.Context, dir string, want identity) ([]string, error) {
	tracked, err := gitcommit.TrackedFiles(ctx, dir)
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, xerrors.Wrap(err, "リポジトリを開けません")
	}

	c := checker{root: root, want: want}
	c.checkLeftovers(tracked)
	c.checkEnv(tracked)
	c.checkMockProvider()
	c.checkClientIDs()
	c.checkSonar()

	return c.failures, xerrors.Wrap(root.Close(), "リポジトリを閉じられません")
}

func (c *checker) checkLeftovers(tracked []string) {
	for _, rel := range tracked {
		if keepsUpstreamName(rel) {
			continue
		}

		info, err := c.root.Lstat(rel)
		if xerrors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}

		if content, ok := c.read(rel); ok && strings.Contains(content, upstreamName) {
			c.failures = append(c.failures, upstreamName+" is left in: "+rel)
		}
	}
}

func (c *checker) checkEnv(tracked []string) {
	for _, rel := range []string{"env/.env", "env/.env.dast"} {
		c.expect(rel, "AUTH_AUDIENCE", c.want.module+"-api", values("AUTH_AUDIENCE="))
	}

	found := false

	for _, rel := range tracked {
		if strings.HasPrefix(rel, "env/.env") {
			found = true

			c.expect(rel, "APP_NAME", c.want.app, values("APP_NAME="))
		}
	}

	if !found {
		c.failures = append(c.failures, "env/.env* が 1 つもありません")
	}
}

func (c *checker) checkMockProvider() {
	content, ok := c.read(mockConfig)
	if !ok {
		return
	}

	claims, err := mockClaims(content)
	if err != nil {
		c.failures = append(c.failures, fmt.Sprintf("%s: %v", mockConfig, err))

		return
	}

	if len(claims) == 0 {
		c.failures = append(c.failures, mockConfig+": claims が 1 つもありません")
	}

	api, client := c.want.module+"-api", c.want.module+"-client"

	for _, claim := range claims {
		if !reflect.DeepEqual(claim["aud"], []any{api, client}) {
			c.failures = append(c.failures, fmt.Sprintf("mock provider aud: want [%s %s], got %v", api, client, claim["aud"]))
		}

		if claim["azp"] != client {
			c.failures = append(c.failures, fmt.Sprintf("mock provider azp: want %s, got %v", client, claim["azp"]))
		}
	}
}

func (c *checker) checkClientIDs() {
	for _, rel := range []string{runtimeCheck, dastWorkflow} {
		c.expect(rel, "client_id", c.want.module+"-client", clientIDs)
	}
}

func (c *checker) checkSonar() {
	if _, err := c.root.Stat(sonarWorkflow); xerrors.Is(err, fs.ErrNotExist) {
		return
	}

	owner, name, _ := strings.Cut(c.want.repository, "/")

	c.expect(sonarProperties, "sonar.projectKey", owner+"_"+name, values("sonar.projectKey="))
	c.expect(sonarProperties, "sonar.organization", strings.ToLower(owner), values("sonar.organization="))
	c.expect(sonarProperties, "sonar.projectName", name, values("sonar.projectName="))
}

// expect は、rel の本文から extract が取り出す値が want であることを確かめる。
func (c *checker) expect(rel, name, want string, extract func(content string) string) {
	content, ok := c.read(rel)
	if !ok {
		return
	}

	if got := extract(content); got != want {
		c.failures = append(c.failures, fmt.Sprintf("%s %s: want '%s', got '%s'", rel, name, want, got))
	}
}

func (c *checker) read(rel string) (string, bool) {
	content, err := c.root.ReadFile(rel)
	if err != nil {
		c.failures = append(c.failures, fmt.Sprintf("%s を読めません: %v", rel, err))
	}

	return string(content), err == nil
}

// keepsUpstreamName は、rel が古い名前を残してよいファイルかを返す。
//
// moduletarget の判定は使わない。使うと、置換の対象から漏れたファイルがここでも見えない。
func keepsUpstreamName(rel string) bool {
	if strings.HasPrefix(rel, setupDir) {
		return !strings.HasSuffix(rel, ".go")
	}

	base := path.Base(rel)
	generated := func(suffix string) bool { return strings.HasSuffix(rel, suffix) }

	return strings.HasPrefix(rel, "docs/") ||
		slices.Contains([]string{".codex/scripts/gh-pr-merge.sh", ".codex/rules/github.rules"}, rel) ||
		slices.ContainsFunc([]string{".gen.go", ".sql.go", "_mock.go", "/openapi.gen.yaml"}, generated) ||
		strings.HasPrefix(base, "mock_") && strings.HasSuffix(base, ".go")
}

// values は、prefix で始まる行の続きを、改行でつないで返す関数を返す。
func values(prefix string) func(content string) string {
	return func(content string) string {
		var found []string

		for line := range strings.SplitSeq(content, "\n") {
			if value, ok := strings.CutPrefix(line, prefix); ok {
				found = append(found, value)
			}
		}

		return strings.TrimRight(strings.Join(found, "\n"), "\n")
	}
}

// clientIDs は、行ごとに最後の client_id の値を、改行でつないで返す。
func clientIDs(content string) string {
	var found []string

	for line := range strings.SplitSeq(content, "\n") {
		if at := strings.LastIndex(line, clientID); at >= 0 {
			value := line[at+len(clientID):]
			if end := strings.IndexAny(value, `'" `); end >= 0 {
				value = value[:end]
			}

			found = append(found, value)
		}
	}

	return strings.TrimRight(strings.Join(found, "\n"), "\n")
}

// mockClaims は、認証サーバの設定にある対応ごとの claims を返す。
//
// 構造体へ読むと、大文字と小文字だけが違うキーも受け入れてしまうので、map で読む。
func mockClaims(content string) ([]map[string]any, error) {
	var config map[string]any
	if err := json.Unmarshal([]byte(content), &config); err != nil {
		return nil, xerrors.Wrap(err, "JSON を読めません")
	}

	callbacks, err := objects(config, "tokenCallbacks")
	if err != nil {
		return nil, err
	}

	var claims []map[string]any

	for _, callback := range callbacks {
		mappings, err := objects(callback, "requestMappings")
		if err != nil {
			return nil, err
		}

		for _, mapping := range mappings {
			claim, ok := mapping["claims"].(map[string]any)
			if !ok {
				return nil, xerrors.Wrap(errShape, "claims")
			}

			claims = append(claims, claim)
		}
	}

	return claims, nil
}

func objects(parent map[string]any, key string) ([]map[string]any, error) {
	list, ok := parent[key].([]any)
	if !ok {
		return nil, xerrors.Wrap(errShape, key)
	}

	found := make([]map[string]any, 0, len(list))

	for _, item := range list {
		object, ok := item.(map[string]any)
		if !ok {
			return nil, xerrors.Wrap(errShape, key)
		}

		found = append(found, object)
	}

	return found, nil
}
