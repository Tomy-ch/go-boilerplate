package architest

import (
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	idempotencyKeyHeader = "Idempotency-Key"
	bearerAuthScheme     = "BearerAuth"
	requestBodyField     = "requestBody"
	specPathsDir         = "openapi/paths"
)

var (
	idempotencyKeyMentionRe = regexp.MustCompile(`(?m)^\s*- \$ref:.*/IdempotencyKey\w*\.yaml`)
	bearerAuthMentionRe     = regexp.MustCompile(`(?m)^\s*- BearerAuth:`)
	requestBodyMentionRe    = regexp.MustCompile(`(?m)^\s*requestBody:`)
)

type responseRule struct {
	subject   string
	status    string
	component string
	mention   *regexp.Regexp
	applies   func(spec *openapi3.T, item *openapi3.PathItem, op *openapi3.Operation) bool
}

// TestOpenAPIResponseDeclaration は、共通部品を使う operation が、その部品の返し得る応答を宣言していることを
// 機械検証する。Idempotency-Key を受け取る operation は、同じキーの処理が終わる前の再送に 409 を返し得る。
// security に BearerAuth を含む operation は、認証の依存先が止まると 503 を返し得る。requestBody を持つ
// operation は、本文が上限を超えると 413 を返し得る。どれもハンドラの外か共通処理で決まるため、
// ハンドラを読んでも宣言の漏れに気づけない。
func TestOpenAPIResponseDeclaration(t *testing.T) {
	t.Parallel()

	loader := &openapi3.Loader{IsExternalRefsAllowed: true}
	spec, err := loader.LoadFromFile(filepath.Join(moduleRoot(t), filepath.FromSlash(specSourceFile)))
	require.NoError(t, err)
	require.NotNil(t, spec.Paths)

	sources := specPathSources(t)

	for _, rule := range responseRules() {
		subjects, violations := rule.inspect(spec)
		t.Logf("%s の対象: %d 件", rule.subject, len(subjects))

		assert.Empty(t, rule.undetected(sources, subjects),
			rule.subject+" は定義に書かれているのに、対象の operation を 1 件も検出できない。"+
				"applies の判定が定義の書き方に合っているかを確かめること")
		assert.Empty(t, violations,
			"共通部品が返し得る応答を宣言していない operation がある。"+
				"各行の operation の responses に、示した応答を足して make gen-api を実行すること")
	}
}

func Test_responseRule_inspect(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("小文字で書いた Idempotency-Key も対象にし、409 があれば違反にしない", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/messages:
    post:
      operationId: PostMessages
      parameters:
        - { name: idempotency-key, in: header, schema: { type: string } }
      responses:
        '201': { description: ok }
        '409': { description: conflict }
`)
			subjects, violations := idempotencyKeyRule().inspect(spec)

			assert.Equal(t, []string{"POST /v1/messages (PostMessages)"}, subjects)
			assert.Empty(t, violations)
		})

		t.Run("BearerAuth を要求し 503 を宣言した operation は違反にならない", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/purchases:
    get:
      operationId: GetPurchases
      security: [ { BearerAuth: [] } ]
      responses:
        '200': { description: ok }
        '503': { description: unavailable }
`)
			subjects, violations := bearerAuthRule().inspect(spec)

			assert.Equal(t, []string{"GET /v1/purchases (GetPurchases)"}, subjects)
			assert.Empty(t, violations)
		})

		t.Run("requestBody を持ち 413 を宣言した operation は違反にならない", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/messages:
    post:
      operationId: PostMessages
      requestBody: { content: { application/json: { schema: { type: object } } } }
      responses:
        '201': { description: ok }
        '413': { description: too large }
`)
			subjects, violations := requestBodyRule().inspect(spec)

			assert.Equal(t, []string{"POST /v1/messages (PostMessages)"}, subjects)
			assert.Empty(t, violations)
		})

		t.Run("共通部品を使わない operation はどの規則の対象にもならない", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /health:
    get:
      operationId: GetHealth
      parameters:
        - { name: Idempotency-Key, in: query, schema: { type: string } }
      security: [ { BasicAuth: [] } ]
      responses:
        '200': { description: ok }
`)
			for _, rule := range responseRules() {
				subjects, violations := rule.inspect(spec)

				assert.Empty(t, subjects)
				assert.Empty(t, violations)
			}
		})

		t.Run("security を空にした operation は文書全体の BearerAuth を引き継がない", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /health:
    get:
      operationId: GetHealth
      security: []
      responses:
        '200': { description: ok }
security: [ { BearerAuth: [] } ]
`)
			subjects, _ := bearerAuthRule().inspect(spec)

			assert.Empty(t, subjects)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("409 の無い問い合わせの回答を、足す応答とともに報告する", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/inquiries/{inquiryId}/messages:
    post:
      operationId: PostInquiriesDetailMessages
      parameters:
        - { name: Idempotency-Key, in: header, schema: { type: string } }
      responses:
        '201': { description: ok }
        '422': { description: unprocessable }
`)
			_, violations := idempotencyKeyRule().inspect(spec)

			assert.Equal(t, []string{
				specSourceFile + ": POST /v1/inquiries/{inquiryId}/messages (PostInquiriesDetailMessages): " +
					"Idempotency-Key を使うのに '409' が無い（components/schemas/errors/Conflict409.yaml を $ref で足す）",
			}, violations)
		})

		t.Run("503 の無い発送と配達を、昇順に両方報告する", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/purchases/{purchaseCode}/ship:
    patch:
      operationId: PatchPurchasesShip
      security: [ { BearerAuth: [] } ]
      responses:
        '200': { description: ok }
        '500': { description: error }
  /v1/purchases/{purchaseCode}/deliver:
    patch:
      operationId: PatchPurchasesDeliver
      security: [ { BearerAuth: [] } ]
      responses:
        '200': { description: ok }
        '500': { description: error }
`)
			_, violations := bearerAuthRule().inspect(spec)

			const missing = ": BearerAuth を使うのに '503' が無い" +
				"（components/schemas/errors/ServiceUnavailable503.yaml を $ref で足す）"
			assert.Equal(t, []string{
				specSourceFile + ": PATCH /v1/purchases/{purchaseCode}/deliver (PatchPurchasesDeliver)" + missing,
				specSourceFile + ": PATCH /v1/purchases/{purchaseCode}/ship (PatchPurchasesShip)" + missing,
			}, violations)
		})

		t.Run("path に置いた Idempotency-Key も対象にする", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/messages:
    parameters:
      - { name: Idempotency-Key, in: header, schema: { type: string } }
    post:
      operationId: PostMessages
      responses:
        '201': { description: ok }
`)
			_, violations := idempotencyKeyRule().inspect(spec)

			require.Len(t, violations, 1)
			assert.Contains(t, violations[0], "POST /v1/messages (PostMessages): Idempotency-Key を使うのに '409' が無い")
		})

		t.Run("別の名前の部品を $ref で参照した Idempotency-Key も対象にする", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/messages:
    post:
      operationId: PostMessages
      parameters:
        - $ref: '#/components/parameters/RetryKey'
      responses:
        '201': { description: ok }
components:
  parameters:
    RetryKey: { name: Idempotency-Key, in: header, schema: { type: string } }
`)
			_, violations := idempotencyKeyRule().inspect(spec)

			require.Len(t, violations, 1)
			assert.Contains(t, violations[0], "POST /v1/messages (PostMessages): Idempotency-Key を使うのに '409' が無い")
		})

		t.Run("requestBody を持つのに 413 を宣言していない operation を違反にする", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/messages:
    post:
      operationId: PostMessages
      requestBody: { content: { application/json: { schema: { type: object } } } }
      responses:
        '201': { description: ok }
`)
			_, violations := requestBodyRule().inspect(spec)

			require.Len(t, violations, 1)
			assert.Contains(t, violations[0], "POST /v1/messages (PostMessages): requestBody を使うのに '413' が無い")
		})

		t.Run("文書全体から引き継いだ BearerAuth も対象にする", func(t *testing.T) {
			t.Parallel()

			spec := loadSpec(t, `
  /v1/purchases:
    get:
      operationId: GetPurchases
      responses:
        '200': { description: ok }
security: [ { BearerAuth: [] } ]
`)
			_, violations := bearerAuthRule().inspect(spec)

			require.Len(t, violations, 1)
			assert.Contains(t, violations[0], "GET /v1/purchases (GetPurchases): BearerAuth を使うのに '503' が無い")
		})
	})
}

func Test_declarationSite(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別ファイルに置いた path は、そのファイルを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "openapi/paths/v1/users.yaml",
				declarationSite(&openapi3.PathItem{Ref: "./paths/v1/users.yaml"}))
		})

		t.Run("正本に直接書いた path は、正本を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, specSourceFile, declarationSite(&openapi3.PathItem{}))
		})
	})
}

func Test_responseRule_undetected(t *testing.T) {
	t.Parallel()

	sources := map[string]string{
		"openapi/paths/v1/b.yaml": "post:\n  security:\n    - BearerAuth: []\n",
		"openapi/paths/v1/c.yaml": "post:\n  requestBody:\n    required: true\n",
		"openapi/paths/v1/a.yaml": "post:\n  parameters:\n" +
			"    - $ref: '../../components/parameters/idempotency/IdempotencyKeyParam.yaml'\n",
		"openapi/paths/health.yaml": "get:\n  description: Idempotency-Key と BearerAuth を使わない。\n" +
			"  parameters:\n    - name: Idempotency-Key\n      in: query\n" +
			"  security:\n    - BearerAuthRegistration: []\n",
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("対象を検出できていれば空を返す", func(t *testing.T) {
			t.Parallel()

			for _, rule := range responseRules() {
				assert.Empty(t, rule.undetected(sources, []string{"POST /v1/a (PostA)"}))
			}
		})

		t.Run("定義のどこにも書かれていなければ、対象が 0 件でも空を返す", func(t *testing.T) {
			t.Parallel()

			unrelated := map[string]string{"openapi/paths/health.yaml": sources["openapi/paths/health.yaml"]}

			for _, rule := range responseRules() {
				assert.Empty(t, rule.undetected(unrelated, nil))
			}
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Idempotency-Key が書かれているのに対象が 0 件なら、書いたファイルを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]string{"openapi/paths/v1/a.yaml"},
				idempotencyKeyRule().undetected(sources, nil))
		})

		t.Run("BearerAuth が書かれているのに対象が 0 件なら、書いたファイルを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"openapi/paths/v1/b.yaml"}, bearerAuthRule().undetected(sources, nil))
		})

		t.Run("requestBody が書かれているのに対象が 0 件なら、書いたファイルを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"openapi/paths/v1/c.yaml"}, requestBodyRule().undetected(sources, nil))
		})
	})
}

func responseRules() []responseRule {
	return []responseRule{idempotencyKeyRule(), bearerAuthRule(), requestBodyRule()}
}

func idempotencyKeyRule() responseRule {
	return responseRule{
		subject:   idempotencyKeyHeader,
		status:    "409",
		component: "Conflict409.yaml",
		mention:   idempotencyKeyMentionRe,
		applies: func(_ *openapi3.T, item *openapi3.PathItem, op *openapi3.Operation) bool {
			return hasHeader(op.Parameters, idempotencyKeyHeader) || hasHeader(item.Parameters, idempotencyKeyHeader)
		},
	}
}

func bearerAuthRule() responseRule {
	return responseRule{
		subject:   bearerAuthScheme,
		status:    "503",
		component: "ServiceUnavailable503.yaml",
		mention:   bearerAuthMentionRe,
		applies: func(spec *openapi3.T, _ *openapi3.PathItem, op *openapi3.Operation) bool {
			security := spec.Security
			if op.Security != nil {
				security = *op.Security
			}
			for _, requirement := range security {
				if _, ok := requirement[bearerAuthScheme]; ok {
					return true
				}
			}
			return false
		},
	}
}

func requestBodyRule() responseRule {
	return responseRule{
		subject:   requestBodyField,
		status:    "413",
		component: "PayloadTooLarge413.yaml",
		mention:   requestBodyMentionRe,
		applies: func(_ *openapi3.T, _ *openapi3.PathItem, op *openapi3.Operation) bool {
			return op.RequestBody != nil
		},
	}
}

func hasHeader(parameters openapi3.Parameters, name string) bool {
	for _, p := range parameters {
		if p != nil && p.Value != nil && p.Value.In == openapi3.ParameterInHeader && strings.EqualFold(p.Value.Name, name) {
			return true
		}
	}
	return false
}

func declarationSite(item *openapi3.PathItem) string {
	if item.Ref == "" {
		return specSourceFile
	}
	return pathpkg.Join(pathpkg.Dir(specSourceFile), item.Ref)
}

func (r responseRule) inspect(spec *openapi3.T) ([]string, []string) {
	var subjects, violations []string
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if !r.applies(spec, item, op) {
				continue
			}
			subject := method + " " + path + " (" + op.OperationID + ")"
			subjects = append(subjects, subject)
			if op.Responses.Value(r.status) == nil {
				violations = append(violations, declarationSite(item)+": "+subject+": "+r.subject+" を使うのに '"+r.status+
					"' が無い（components/schemas/errors/"+r.component+" を $ref で足す）")
			}
		}
	}
	sort.Strings(subjects)
	sort.Strings(violations)
	return subjects, violations
}

// undetected は、規則の対象が 1 件も無いときに、共通部品の名前が書かれたファイルを返します。
// サンプル API を削除すると対象は正しく 0 件になるため、件数だけでは検出の空振りと区別できません。
// 見るのは openapi/paths の通常の書き方だけで、ほかの書き方の検出は inspect のテストが固定します。
func (r responseRule) undetected(sources map[string]string, subjects []string) []string {
	if len(subjects) > 0 {
		return nil
	}
	var files []string
	for file, src := range sources {
		if r.mention.MatchString(src) {
			files = append(files, file)
		}
	}
	sort.Strings(files)
	return files
}

func specPathSources(t *testing.T) map[string]string {
	t.Helper()

	root := moduleRoot(t)
	sources := map[string]string{}
	err := walkFiles(filepath.Join(root, filepath.FromSlash(specPathsDir)), isYAMLFile, func(path string, content []byte) {
		sources[repoRelative(root, path)] = string(content)
	})
	require.NoError(t, err)
	return sources
}

func loadSpec(t *testing.T, paths string) *openapi3.T {
	t.Helper()

	spec, err := openapi3.NewLoader().LoadFromData([]byte(
		"openapi: 3.0.3\ninfo: { title: sample, version: '1' }\npaths:" + paths,
	))
	require.NoError(t, err)
	return spec
}
