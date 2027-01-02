package architest

import (
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	brokerAdapterDir = "internal/infrastructure/queue/sqs"
	// realtimeInfraDir は、instance 間の通知の fan-out に SNS / SQS を使う実装の置き場所です（ADR-0077）。
	realtimeInfraDir = "internal/infrastructure/realtime"
	awsServicePath   = "github.com/aws/aws-sdk-go-v2/service"
)

// TestBrokerSDKIsConfined は、broker の adapter を import するのが結線だけで、broker の SDK を import するのが
// adapter と realtime の fan-out だけであることを検査する（ADR-0056 の E3 の import の側）。
// scripts の確認用の道具は、バイナリに入らないため対象にしない。
func TestBrokerSDKIsConfined(t *testing.T) {
	t.Parallel()

	root := moduleRoot(t)
	var violations []string
	sdkFiles := 0
	for _, dir := range moduleSubdirs(t, "cmd", "internal", "pkg") {
		files := 0
		require.NoError(t, walkProductionGoFiles(dir, func(file string, content []byte) {
			files++
			rel, err := filepath.Rel(root, file)
			require.NoError(t, err)
			imports := importPaths(content)
			if slices.ContainsFunc(imports, isBrokerSDK) {
				sdkFiles++
			}
			violations = append(violations, brokerImportViolations(filepath.ToSlash(rel), imports)...)
		}))
		require.NotZero(t, files, "%s の Go ファイルが 0 件（走査を疑う）", dir)
	}
	// adapter と fan-out はサンプルの撤去の後も残るため、0 件は走査の故障を意味する。
	require.NotZero(t, sdkFiles, "broker の SDK を import するファイルが 0 件（走査を疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations)
}

// brokerImportViolations は、rel（repo root 相対）のファイルの imports のうち、置いてはいけない broker の import を返す。
func brokerImportViolations(rel string, imports []string) []string {
	dir := path.Dir(rel)
	var out []string
	for _, imported := range imports {
		if isWithin(imported, "go-boilerplate/"+brokerAdapterDir) && !selectsBroker(dir) {
			out = append(out, rel+": broker の adapter を import している。seam の interface を使い、adapter は DI か publisher で選ぶこと: "+imported)
		}
		if isBrokerSDK(imported) && !usesBrokerSDK(dir) {
			out = append(out, rel+": broker の SDK を import している。SDK は adapter の package の中だけで使うこと: "+imported)
		}
	}
	return out
}

// selectsBroker は、dir が broker の adapter を選ぶ結線か、adapter 自身かを返す。
func selectsBroker(dir string) bool {
	return dir == "internal/di/module" || dir == "internal/infrastructure/publisher" || isWithin(dir, brokerAdapterDir)
}

func usesBrokerSDK(dir string) bool {
	return isWithin(dir, brokerAdapterDir) || isWithin(dir, realtimeInfraDir+"/aws") || isWithin(dir, realtimeInfraDir+"/testkit")
}

func isBrokerSDK(imported string) bool {
	return isWithin(imported, awsServicePath+"/sqs") || isWithin(imported, awsServicePath+"/sns")
}

// isWithin は、p が base 自身か、その下かを返す。
func isWithin(p, base string) bool {
	return p == base || strings.HasPrefix(p, base+"/")
}

// importPaths は、import 宣言が挙げる package の path を返す。
func importPaths(content []byte) []string {
	var paths []string
	tokens := scanGoTokens(content)
	for i, tok := range tokens {
		if tok.text != "import" {
			continue
		}
		for _, spec := range importSpecs(tokens[i+1:]) {
			if !isStringLiteral(spec) {
				continue
			}
			if imported, err := strconv.Unquote(spec.text); err == nil {
				paths = append(paths, imported)
			}
		}
	}
	return paths
}

func Test_brokerImportViolations(t *testing.T) {
	t.Parallel()

	adapter := []string{"go-boilerplate/" + brokerAdapterDir}
	sdk := []string{awsServicePath + "/sqs"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結線が adapter を import しても違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, brokerImportViolations("internal/di/module/x.go", adapter))
			assert.Empty(t, brokerImportViolations("internal/infrastructure/publisher/x.go", adapter))
		})

		t.Run("adapter と realtime の fan-out が SDK を import しても違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, brokerImportViolations(brokerAdapterDir+"/x.go", sdk))
			assert.Empty(t, brokerImportViolations(realtimeInfraDir+"/aws/x.go", sdk))
			assert.Empty(t, brokerImportViolations(realtimeInfraDir+"/testkit/x.go", sdk))
		})

		t.Run("adapter と fan-out の下の package の import も違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, brokerImportViolations(brokerAdapterDir+"/sub/x.go", adapter))
			assert.Empty(t, brokerImportViolations(brokerAdapterDir+"/sub/x.go", sdk))
			assert.Empty(t, brokerImportViolations(realtimeInfraDir+"/aws/sub/x.go", sdk))
		})

		t.Run("broker でない AWS の SDK は対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, brokerImportViolations("internal/usecase/x.go", []string{awsServicePath + "/s3"}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結線でない場所が adapter を import すると、ファイルと import を挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"internal/usecase/outbox/x.go: broker の adapter を import している。seam の interface を使い、" +
					"adapter は DI か publisher で選ぶこと: go-boilerplate/internal/infrastructure/queue/sqs",
			}, brokerImportViolations("internal/usecase/outbox/x.go", adapter))
			assert.Len(t, brokerImportViolations("internal/controller/worker/x.go", adapter), 1)
			assert.Len(t, brokerImportViolations(realtimeInfraDir+"/aws/x.go", adapter), 1)
			assert.Len(t, brokerImportViolations("cmd/x.go", adapter), 1)
		})

		t.Run("結線の親や下の package が adapter を import すると返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, brokerImportViolations("internal/di/x.go", adapter), 1)
			assert.Len(t, brokerImportViolations("internal/infrastructure/publisher/sub/x.go", adapter), 1)
		})

		t.Run("結線でない場所が adapter の下の package を import すると返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, brokerImportViolations("internal/usecase/x.go",
				[]string{"go-boilerplate/" + brokerAdapterDir + "/sub"}), 1)
		})

		t.Run("adapter と fan-out の外が SDK を import すると、ファイルと import を挙げる", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"pkg/x/x.go: broker の SDK を import している。SDK は adapter の package の中だけで使うこと: " +
					"github.com/aws/aws-sdk-go-v2/service/sns",
			}, brokerImportViolations("pkg/x/x.go", []string{awsServicePath + "/sns"}))
			assert.Len(t, brokerImportViolations("internal/controller/worker/x.go", []string{awsServicePath + "/sqs/types"}), 1)
			assert.Len(t, brokerImportViolations(realtimeInfraDir+"/local/x.go", sdk), 1)
		})

		t.Run("結線でも SDK を import すると返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, brokerImportViolations("internal/di/module/x.go", sdk), 1)
			assert.Len(t, brokerImportViolations("internal/infrastructure/publisher/x.go", sdk), 1)
		})

		t.Run("名前の前半だけが同じ package が import すると返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, brokerImportViolations(brokerAdapterDir+"extra/x.go", adapter), 1)
			assert.Len(t, brokerImportViolations(brokerAdapterDir+"extra/x.go", sdk), 1)
			assert.Len(t, brokerImportViolations(realtimeInfraDir+"/awsextra/x.go", sdk), 1)
		})
	})
}

func Test_importPaths(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別名、blank import、生の文字列、前にコメントのある import を、括弧の有無によらず返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{"a/one", "b/two", "c/three", "d/four", "e/five"}, importPaths(goSource(
				`import "a/one"`,
				"import (",
				`	q "b/two"`,
				`	_ "c/three"`,
				"	`d/four`",
				")",
				`/* 注記 */ import "e/five"`,
			)))
		})

		t.Run("コメントと、import でない文字列は返さない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, importPaths(goSource(
				`// import "a/one"`,
				`var x = "b/two"`,
			)))
		})
	})
}
