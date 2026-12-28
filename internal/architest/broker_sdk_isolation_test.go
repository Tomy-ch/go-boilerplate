package architest

import (
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	brokerAdapterDir = "internal/infrastructure/queue/sqs"
	// realtimeInfraDir は、worker と outbox の seam の外で SNS / SQS を使う fan-out の置き場所です（ADR-0073）。
	realtimeInfraDir = "internal/infrastructure/realtime"
)

var (
	brokerAdapterImportRe = regexp.MustCompile(`"go-boilerplate/` + brokerAdapterDir + `(?:/[^"]*)?"`)
	brokerSDKImportRe     = regexp.MustCompile(`"github\.com/aws/aws-sdk-go-v2/service/(?:sqs|sns)(?:/[^"]*)?"`)
)

// TestBrokerSDKIsConfined は、broker の adapter を import するのが結線だけで、broker の SDK を import するのが
// adapter と realtime の fan-out だけであることを検査する（ADR-0053 の E3 の import の側）。
// scripts の確認用の道具は、バイナリに入らないため対象にしない。
func TestBrokerSDKIsConfined(t *testing.T) {
	t.Parallel()

	root := moduleRoot(t)
	var violations []string
	sdkFiles := 0
	for _, dir := range moduleSubdirs(t, "cmd", "internal", "pkg") {
		require.NoError(t, walkProductionGoFiles(dir, func(file string, content []byte) {
			rel, err := filepath.Rel(root, file)
			require.NoError(t, err)
			if brokerSDKImportRe.Match(content) {
				sdkFiles++
			}
			violations = append(violations, brokerImportViolations(filepath.ToSlash(rel), content)...)
		}))
	}
	// adapter と fan-out はサンプルの撤去の後も残るため、0 件は走査の故障を意味する。
	require.NotZero(t, sdkFiles, "broker の SDK を import するファイルが 0 件（走査を疑う）")

	sort.Strings(violations)
	assert.Empty(t, violations)
}

// brokerImportViolations は、rel（repo root 相対）のファイルが持つ、置いてはいけない broker の import を返す。
func brokerImportViolations(rel string, content []byte) []string {
	var out []string
	if brokerAdapterImportRe.Match(content) && !selectsBroker(rel) {
		out = append(out, rel+": broker の adapter を import している。seam の interface を使い、adapter は DI か publisher で選ぶこと。")
	}
	if brokerSDKImportRe.Match(content) && !strings.HasPrefix(rel, brokerAdapterDir+"/") && !strings.HasPrefix(rel, realtimeInfraDir+"/") {
		out = append(out, rel+": broker の SDK を import している。SDK は adapter の package の中だけで使うこと。")
	}
	return out
}

// selectsBroker は、rel が broker の adapter を選ぶ結線か、adapter 自身かを返す。
func selectsBroker(rel string) bool {
	switch path.Dir(rel) {
	case "internal/di/module", "internal/infrastructure/publisher":
		return true
	default:
		return strings.HasPrefix(rel, brokerAdapterDir+"/")
	}
}

func Test_brokerImportViolations(t *testing.T) {
	t.Parallel()

	adapter := goSource(`import "go-boilerplate/` + brokerAdapterDir + `"`)
	sdk := goSource(`import "github.com/aws/aws-sdk-go-v2/service/sqs"`)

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
		})

		t.Run("broker でない AWS の SDK は対象にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, brokerImportViolations("internal/usecase/x.go",
				goSource(`import "github.com/aws/aws-sdk-go-v2/service/s3"`)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結線でない場所が adapter を import すると返す", func(t *testing.T) {
			t.Parallel()

			for _, rel := range []string{
				"internal/usecase/outbox/x.go", "internal/controller/worker/x.go", "internal/infrastructure/realtime/aws/x.go",
				"internal/di/x.go", "internal/infrastructure/publisher/sub/x.go", "cmd/x.go",
			} {
				assert.Len(t, brokerImportViolations(rel, adapter), 1, rel)
			}
		})

		t.Run("adapter の外が SDK を import すると、結線でも、別名や下の package でも返す", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, brokerImportViolations("internal/di/module/x.go", sdk), 1)
			assert.Len(t, brokerImportViolations("internal/controller/worker/x.go",
				goSource(`import q "github.com/aws/aws-sdk-go-v2/service/sqs/types"`)), 1)
			assert.Len(t, brokerImportViolations("pkg/x/x.go",
				goSource(`import "github.com/aws/aws-sdk-go-v2/service/sns"`)), 1)
			assert.Len(t, brokerImportViolations(brokerAdapterDir+"extra/x.go", sdk), 1)
		})
	})
}

func Test_selectsBroker(t *testing.T) {
	t.Parallel()

	assert.True(t, selectsBroker("internal/di/module/x.go"))
	assert.True(t, selectsBroker("internal/infrastructure/publisher/x.go"))
	assert.True(t, selectsBroker(brokerAdapterDir+"/x.go"))
	assert.False(t, selectsBroker("internal/di/x.go"))
	assert.False(t, selectsBroker(brokerAdapterDir+"extra/x.go"))
}
