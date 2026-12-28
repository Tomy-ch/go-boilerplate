package architest

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	missingStringBound  = "文字列に maxLength か enum が無い"
	missingIntegerBound = "整数に maximum か、int32・int64 の format が無い"
	missingArrayBound   = "配列に maxItems が無い"
	unsupportedForm     = "使えない形（type は string・integer・boolean と、その配列だけ。合成と content は使わない）"
)

// TestOpenAPIParameterBounds は、全 operation のパラメータが、値の大きさの上限を宣言していることを機械検証する。
// リクエストの本文は、全体の大きさの上限が別にあるため対象にしない。
func TestOpenAPIParameterBounds(t *testing.T) {
	t.Parallel()

	loader := &openapi3.Loader{IsExternalRefsAllowed: true}
	spec, err := loader.LoadFromFile(filepath.Join(moduleRoot(t), filepath.FromSlash(specSourceFile)))
	require.NoError(t, err)
	require.NotNil(t, spec.Paths)

	count, violations := inspectParameterBounds(spec)
	t.Logf("対象のパラメータ: %d 件", count)

	assert.Empty(t, violations,
		"値の大きさの上限を宣言していないパラメータがある。各行のパラメータに上限を足して make gen-api を実行すること")
}

func Test_inspectParameterBounds(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("リクエストの本文とレスポンスの上限の無い文字列は対象にしない", func(t *testing.T) {
			t.Parallel()

			count, violations := inspectParameterBounds(loadSpec(t, `
  /v1/messages:
    post:
      operationId: PostMessages
      requestBody: { content: { application/json: { schema: { type: string } } } }
      responses:
        '201':
          description: ok
          headers: { X-Next: { schema: { type: string } } }
          content: { application/json: { schema: { type: string } } }
`))

			assert.Zero(t, count)
			assert.Empty(t, violations)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("path・query・header・cookie のどれも、path に置いたものと $ref の先まで、昇順に報告する", func(t *testing.T) {
			t.Parallel()

			count, violations := inspectParameterBounds(loadSpec(t, `
  /v1/messages/{id}:
    parameters:
      - { name: id, in: path, required: true, schema: { type: string } }
    get:
      operationId: GetMessage
      parameters:
        - { name: q, in: query, schema: { $ref: '#/components/schemas/Text' } }
        - { name: page, in: query, schema: { type: integer, maximum: 10 } }
        - $ref: '#/components/parameters/Trace'
        - { name: session, in: cookie, schema: { type: string } }
      responses:
        '200': { description: ok }
components:
  schemas:
    Text: { type: string }
  parameters:
    Trace: { name: X-Trace, in: header, schema: { type: string } }
`))

			const site = specSourceFile + ": GET /v1/messages/{id} (GetMessage): "
			assert.Equal(t, 5, count)
			assert.Equal(t, []string{
				site + "cookie の session: " + missingStringBound,
				site + "header の X-Trace（#/components/parameters/Trace）: " + missingStringBound,
				site + "path の id: " + missingStringBound,
				site + "query の q: " + missingStringBound,
			}, violations)
		})

		t.Run("path の宣言は、書き直していない操作の分だけを報告する", func(t *testing.T) {
			t.Parallel()

			count, violations := inspectParameterBounds(loadSpec(t, `
  /v1/messages/{id}:
    parameters:
      - { name: id, in: path, required: true, schema: { type: string } }
      - { name: id, in: query, schema: { type: string } }
    get:
      operationId: GetMessage
      parameters:
        - { name: id, in: path, required: true, schema: { type: string, maxLength: 5 } }
      responses:
        '200': { description: ok }
    delete:
      operationId: DeleteMessage
      responses:
        '204': { description: ok }
`))

			assert.Equal(t, 4, count)
			assert.Equal(t, []string{
				specSourceFile + ": DELETE /v1/messages/{id} (DeleteMessage): path の id: " + missingStringBound,
				specSourceFile + ": DELETE /v1/messages/{id} (DeleteMessage): query の id: " + missingStringBound,
				specSourceFile + ": GET /v1/messages/{id} (GetMessage): query の id: " + missingStringBound,
			}, violations)
		})

		t.Run("schema でなく content で書いたパラメータを、使えない形と報告する", func(t *testing.T) {
			t.Parallel()

			_, violations := inspectParameterBounds(loadSpec(t, `
  /v1/messages:
    get:
      operationId: GetMessages
      parameters:
        - { name: filter, in: query, content: { application/json: { schema: { type: string, maxLength: 5 } } } }
      responses:
        '200': { description: ok }
`))

			assert.Equal(t,
				[]string{specSourceFile + ": GET /v1/messages (GetMessages): query の filter: " + unsupportedForm},
				violations)
		})
	})
}

func Test_missingBound(t *testing.T) {
	t.Parallel()

	text, integer := schemaOf(openapi3.TypeString), schemaOf(openapi3.TypeInteger)
	array := func(items *openapi3.Schema) *openapi3.Schema {
		return schemaOf(openapi3.TypeArray).WithMaxItems(2).WithItems(items)
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("maxLength か enum のある文字列は、上限があるとみなす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, missingBound(schemaOf(openapi3.TypeString).WithMaxLength(5)))
			assert.Empty(t, missingBound(schemaOf(openapi3.TypeString).WithEnum("a", "b")))
		})

		t.Run("maximum か、int32・int64 の format のある整数は、上限があるとみなす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, missingBound(schemaOf(openapi3.TypeInteger).WithMax(10)))
			assert.Empty(t, missingBound(schemaOf(openapi3.TypeInteger).WithFormat("int32")))
			assert.Empty(t, missingBound(schemaOf(openapi3.TypeInteger).WithFormat("int64")))
		})

		t.Run("maxItems と、上限のある要素を持つ配列は、上限があるとみなす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, missingBound(array(schemaOf(openapi3.TypeString).WithMaxLength(5))))
		})

		t.Run("真偽値は、そのまま上限があるとみなす", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, missingBound(schemaOf(openapi3.TypeBoolean)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("上限の無い文字列は、日時や UUID の format があっても報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, missingStringBound, missingBound(text))
			assert.Equal(t, missingStringBound, missingBound(schemaOf(openapi3.TypeString).WithFormat("date-time")))
			assert.Equal(t, missingStringBound, missingBound(schemaOf(openapi3.TypeString).WithFormat("uuid")))
		})

		t.Run("上限の無い整数は、範囲の決まらない format があっても報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, missingIntegerBound, missingBound(integer))
			assert.Equal(t, missingIntegerBound, missingBound(schemaOf(openapi3.TypeInteger).WithFormat("int99")))
		})

		t.Run("maxItems の無い配列を報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, missingArrayBound,
				missingBound(schemaOf(openapi3.TypeArray).WithItems(schemaOf(openapi3.TypeBoolean))))
		})

		t.Run("配列の要素に上限が無ければ報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, missingStringBound, missingBound(array(text)))
			assert.Equal(t, missingIntegerBound, missingBound(array(integer)))
		})

		t.Run("配列の配列は、要素が自分自身を指していても、使えない形と報告する", func(t *testing.T) {
			t.Parallel()

			cyclic := schemaOf(openapi3.TypeArray).WithMaxItems(2)
			cyclic.Items = openapi3.NewSchemaRef("", cyclic)

			assert.Equal(t, unsupportedForm, missingBound(cyclic))
			assert.Equal(t, unsupportedForm, missingBound(array(array(schemaOf(openapi3.TypeBoolean)))))
		})

		t.Run("要素の宣言の無い配列は、使えない形と報告する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, unsupportedForm, missingBound(schemaOf(openapi3.TypeArray).WithMaxItems(2)))
		})

		t.Run("type の無い schema と、合成した schema と、数値や object の型は、使えない形と報告する", func(t *testing.T) {
			t.Parallel()

			bounded := schemaOf(openapi3.TypeString).WithMaxLength(5)
			composed := openapi3.SchemaRefs{openapi3.NewSchemaRef("", bounded)}
			oneOf, anyOf, allOf := *bounded, *bounded, *bounded
			oneOf.OneOf, anyOf.AnyOf, allOf.AllOf = composed, composed, composed

			assert.Equal(t, unsupportedForm, missingBound(nil))
			assert.Equal(t, unsupportedForm, missingBound(&openapi3.Schema{}))
			assert.Equal(t, unsupportedForm, missingBound(&oneOf))
			assert.Equal(t, unsupportedForm, missingBound(&anyOf))
			assert.Equal(t, unsupportedForm, missingBound(&allOf))
			assert.Equal(t, unsupportedForm, missingBound(schemaOf(openapi3.TypeNumber).WithMax(10)))
			assert.Equal(t, unsupportedForm, missingBound(schemaOf(openapi3.TypeObject)))
		})
	})
}

func schemaOf(typ string) *openapi3.Schema {
	return &openapi3.Schema{Type: &openapi3.Types{typ}}
}

func inspectParameterBounds(spec *openapi3.T) (int, []string) {
	count := 0
	var violations []string
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			for _, p := range effectiveParameters(item, op) {
				count++
				reason := missingBound(schemaValue(p.Value.Schema))
				if reason == "" {
					continue
				}
				violations = append(violations, declarationSite(item)+": "+method+" "+path+" ("+op.OperationID+"): "+
					p.Value.In+" の "+p.Value.Name+refNote(p.Ref)+": "+reason)
			}
		}
	}
	slices.Sort(violations)
	return count, violations
}

// effectiveParameters は、op が受け取るパラメータを返します。op が同じ name と in で書き直した path の宣言は使われないため除きます。
func effectiveParameters(item *openapi3.PathItem, op *openapi3.Operation) openapi3.Parameters {
	inherited := slices.DeleteFunc(slices.Clone(item.Parameters), func(p *openapi3.ParameterRef) bool {
		return op.Parameters.GetByInAndName(p.Value.In, p.Value.Name) != nil
	})
	return slices.Concat(inherited, op.Parameters)
}

func refNote(ref string) string {
	if ref == "" {
		return ""
	}
	return "（" + ref + "）"
}

// missingBound は、schema を断る理由を返します。上限を持つ形なら空文字列を返します。
// 配列の配列は、OpenAPI がパラメータでの送り方を決めていないため断ります。
func missingBound(schema *openapi3.Schema) string {
	if schema == nil || len(schema.OneOf)+len(schema.AnyOf)+len(schema.AllOf) > 0 {
		return unsupportedForm
	}
	switch {
	case schema.Type.Is(openapi3.TypeBoolean):
		return ""
	case schema.Type.Is(openapi3.TypeString):
		if schema.MaxLength == nil && len(schema.Enum) == 0 {
			return missingStringBound
		}
		return ""
	case schema.Type.Is(openapi3.TypeInteger):
		if schema.Max == nil && schema.Format != "int32" && schema.Format != "int64" {
			return missingIntegerBound
		}
		return ""
	case schema.Type.Is(openapi3.TypeArray):
		if schema.MaxItems == nil {
			return missingArrayBound
		}
		items := schemaValue(schema.Items)
		if items != nil && items.Type.Is(openapi3.TypeArray) {
			return unsupportedForm
		}
		return missingBound(items)
	}
	return unsupportedForm
}

func schemaValue(ref *openapi3.SchemaRef) *openapi3.Schema {
	if ref == nil {
		return nil
	}
	return ref.Value
}
