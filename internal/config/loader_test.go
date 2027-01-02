package config

import (
	"bytes"
	"fmt"
	"os"
	"reflect" //nolint:depguard // テスト専用。envspec.go のタグから env キー集合を導出するのに reflect が必須で、代替は env ファイルの写経になり検証にならない（本番コードは reflect を使わない）。
	"slices"
	"strconv"
	"strings"
	"testing"

	root "go-boilerplate"

	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var renamedGetters = map[string]string{
	"TimeZone":           "Timezone",
	"DBName":             "Name",
	"DiscoveryTTL":       "JWKSDiscoveryTTL",
	"UnknownKidCooldown": "JWKSUnknownKIDCooldown",
}

type sequence struct {
	signed   int64
	unsigned uint64
}

//nolint:paralleltest // Load は os.Setenv でグローバル環境を変更するため並列化不可
func TestLoad(t *testing.T) {
	restoreEnvAfterTest(t)

	t.Run("正常系", func(t *testing.T) {
		t.Run("埋め込み env を読み込み環境変数へ反映する", func(t *testing.T) {
			want := parseEmbeddedEnv(t)["APP_NAME"]
			require.NotEmpty(t, want)
			require.NoError(t, os.Unsetenv("APP_NAME"))

			require.NoError(t, Load())
			assert.Equal(t, want, os.Getenv("APP_NAME"))
		})

		t.Run("既存の環境変数は上書きしない", func(t *testing.T) {
			t.Setenv("APP_NAME", "existing-value")

			require.NoError(t, Load())
			assert.Equal(t, "existing-value", os.Getenv("APP_NAME"))
		})

		t.Run("埋め込み env の APP_ENV 素性をパッケージ変数へ捕捉する", func(t *testing.T) {
			// 期待値をハードコードすると別キーへの捕捉ズレを検出できないため、埋め込み env から再導出する。
			t.Setenv("APP_ENV", "injected-at-runtime")
			prev := embeddedAppEnv
			t.Cleanup(func() { embeddedAppEnv = prev })
			embeddedAppEnv = ""

			require.NoError(t, Load())
			assert.Equal(t, parseEmbeddedEnv(t)["APP_ENV"], embeddedAppEnv)
		})
	})
}

func Test_parseEnvFile(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーと値へ解析する", func(t *testing.T) {
			t.Parallel()

			actual, err := parseEnvFile([]byte("FIRST=one\nSECOND=two\n"))
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"FIRST": "one", "SECOND": "two"}, actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解釈できない行がある場合、ファイルの内容を含まないエラーを返す", func(t *testing.T) {
			t.Parallel()

			actual, err := parseEnvFile([]byte("INVALID LINE\nSECOND=following-line\n"))
			assert.Nil(t, actual)
			require.ErrorIs(t, err, ErrFailedToParseEnvFile)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "following-line")
		})
	})
}

func TestEmbeddedEnvConsistency(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("既定値を持たないキーが埋め込み env に全て存在する", func(t *testing.T) {
			t.Parallel()

			embedded := parseEmbeddedEnv(t)

			var required, missing []string
			for key, hasDefault := range declaredEnvKeys(t) {
				if hasDefault {
					continue
				}
				required = append(required, key)
				if _, ok := embedded[key]; !ok {
					missing = append(missing, key)
				}
			}
			require.NotEmpty(t, required, "envDefault 無しのキーが1つも無く、この検証は空振りする")

			slices.Sort(missing)
			assert.Emptyf(t, missing,
				"envspec.go が envDefault 無しで宣言するキーが %s に無い", embeddedEnvFile)
		})

		t.Run("埋め込み env のキーが全て envspec に宣言されている", func(t *testing.T) {
			t.Parallel()

			declared := declaredEnvKeys(t)

			var undeclared []string
			for key := range parseEmbeddedEnv(t) {
				if _, ok := declared[key]; !ok {
					undeclared = append(undeclared, key)
				}
			}

			slices.Sort(undeclared)
			assert.Emptyf(t, undeclared,
				"%s のキーが envspec.go に宣言されていない", embeddedEnvFile)
		})

		t.Run("埋め込み env の OBS_TARGET_STATUS_CODES がテストの期待値と一致する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, expectedObservabilityTargetStatusCodesStr,
				parseEmbeddedEnv(t)["OBS_TARGET_STATUS_CODES"])
		})

		t.Run("接続ドライバーを選ぶキー DB_DRIVER を宣言していない", func(t *testing.T) {
			t.Parallel()

			assert.NotContains(t, declaredEnvKeys(t), "DB_DRIVER")
		})
	})
}

// parseEmbeddedEnv は、埋め込み env ファイルをパースしたキーと値を返します。
func parseEmbeddedEnv(t *testing.T) map[string]string {
	t.Helper()

	b, err := root.FS.ReadFile(embeddedEnvFile)
	require.NoError(t, err)
	kv, err := godotenv.Parse(bytes.NewReader(b))
	require.NoError(t, err)
	require.NotEmpty(t, kv)

	return kv
}

// declaredEnvKeys は、Loader が宣言する環境変数キーから envDefault タグの有無への対応を返します。
// envDefault を持つキーは env ファイルへの記載を省いてよく、持たないキーは記載が要ります
// （env/README.md の Conventions）。
func declaredEnvKeys(t *testing.T) map[string]bool {
	t.Helper()

	keys := map[string]bool{}
	collectEnvKeys(t, reflect.TypeFor[Loader](), "", keys)
	require.NotEmpty(t, keys)

	return keys
}

// collectEnvKeys は、typ の env タグを prefix 付きで keys へ集めます。envPrefix を持つ構造体フィールドは
// その prefix を連ねて再帰します。
func collectEnvKeys(t *testing.T, typ reflect.Type, prefix string, keys map[string]bool) {
	t.Helper()

	for field := range typ.Fields() {
		if p, ok := field.Tag.Lookup("envPrefix"); ok {
			require.Equal(t, reflect.Struct, field.Type.Kind(),
				"envPrefix を持つ %s が構造体でない", field.Name)
			collectEnvKeys(t, field.Type, prefix+p, keys)
			continue
		}

		tag, ok := field.Tag.Lookup("env")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		// env:"-" は caarlos0/env が読み飛ばすため、env ファイルの記載対象にもならない。
		if name == "-" {
			continue
		}
		_, hasDefault := field.Tag.Lookup("envDefault")
		keys[prefix+name] = hasDefault
	}
}

// restoreEnvAfterTest は、テスト終了時に環境変数をテスト開始時点へ戻します。
func restoreEnvAfterTest(t *testing.T) {
	t.Helper()
	snapshot := os.Environ()
	t.Cleanup(func() {
		os.Clearenv()
		for _, kv := range snapshot {
			k, v, _ := strings.Cut(kv, "=")
			//nolint:usetesting // テスト後の環境変数一括復元のため t.Setenv は使用できない
			_ = os.Setenv(k, v)
		}
	})
}

func TestEnvTypeReferenceFields(t *testing.T) {
	t.Parallel()

	assert.ElementsMatch(t, []string{
		"Auth.AllowedAlgorithms",
		"Observability.TargetStatusCodes",
		"SecureCookie.Secure",
		"Security.AllowedOrigins",
	}, referenceFields(reflect.TypeFor[Loader](), ""),
		"参照を持つ入力の項目が変わった。buildConfig と getter で複製し、TestConfigIndependence に確認を足すこと")
}

func Test_referenceFields(t *testing.T) {
	t.Parallel()

	type nested struct {
		Table map[string]int
		Count int
	}
	type sample struct {
		Name   string
		List   []string
		Ptr    *bool
		Any    any
		Func   func()
		Chan   chan int
		Fixed  [2]int
		Slices [1][]int
		Nested nested
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入れ子と配列の中も含めて、参照を持つ項目だけを返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]string{"List", "Ptr", "Any", "Func", "Chan", "Slices", "Nested.Table"},
				referenceFields(reflect.TypeFor[sample](), ""))
		})
	})
}

func TestGetterReadsItsOwnField(t *testing.T) {
	t.Parallel()

	// 真偽値は 1 回では区別できないため、通し番号の各ビットを順に値にする。
	const passes = 8
	for bit := range passes {
		var in Loader
		var seq sequence
		fillDistinct(t, reflect.ValueOf(&in).Elem(), &seq, bit)
		require.Less(t, seq.signed, int64(1<<passes-1), "項目が増え、真偽値を区別できない。passes を増やすこと")

		assert.ElementsMatch(t, []string{
			"Observability.TargetStatusCodes",
			"Security.CIDR",
			"LocalSignIn.ContainerListen",
			"LocalSignIn.MockIssuerPort",
		}, unreadFields(t, in), "そのまま返す getter の無い項目が変わった")
	}
}

func unreadFields(t *testing.T, in Loader) []string {
	t.Helper()

	cfg := buildConfig(in, nil)
	subConfigs := map[string]any{
		"OS":            NewOperatingSystemConfig(cfg),
		"App":           NewApplicationConfig(cfg),
		"Server":        NewServerConfig(cfg),
		"Observability": NewObservabilityConfig(cfg),
		"Metrics":       NewMetricsConfig(cfg),
		"Database":      NewDatabaseConfig(cfg),
		"DBConnection":  NewDBConnectionConfig(cfg),
		"Security":      NewSecurityConfig(cfg),
		"SecureCookie":  NewSecureCookieConfig(cfg),
		"Worker":        NewWorkerConfig(cfg),
		"ConsumerQueue": NewConsumerQueueConfig(cfg),
		"Outbox":        NewOutboxConfig(cfg),
		"Auth":          NewAuthConfig(cfg),
		"ObjectStorage": NewObjectStorageConfig(cfg),
		"Realtime":      NewRealtimeConfig(cfg),
		"Endpoint":      NewEndpointConfig(cfg),
		"LocalSignIn":   NewLocalSignInConfig(cfg),
	}

	loader := reflect.ValueOf(in)
	unread := make([]string, 0, loader.NumField())
	for i := range loader.NumField() {
		category := loader.Type().Field(i).Name
		require.Contains(t, subConfigs, category, "SubConfig を対応づけていない入力がある")
		unread = append(unread, compareGetters(t, category, loader.Field(i), reflect.ValueOf(subConfigs[category]))...)
	}
	return unread
}

func compareGetters(t *testing.T, category string, env, sub reflect.Value) []string {
	t.Helper()

	read := map[string]bool{}
	for i := range sub.NumMethod() {
		name := sub.Type().Method(i).Name
		getter := sub.Method(i)
		field := name
		if renamed, ok := renamedGetters[name]; ok {
			field = renamed
		}
		want := env.FieldByName(field)
		if !want.IsValid() || getter.Type().NumIn() != 0 || getter.Type().NumOut() != 1 ||
			getter.Type().Out(0) != want.Type() {
			continue
		}
		read[field] = true
		assert.Equal(t, want.Interface(), getter.Call(nil)[0].Interface(), category+"."+name)
	}

	var unread []string
	for i := range env.NumField() {
		if name := env.Type().Field(i).Name; !read[name] {
			unread = append(unread, category+"."+name)
		}
	}
	return unread
}

func fillDistinct(t *testing.T, v reflect.Value, seq *sequence, bit int) {
	t.Helper()

	seq.signed++
	seq.unsigned++
	switch {
	case v.Kind() == reflect.Struct:
		for _, field := range v.Fields() {
			fillDistinct(t, field, seq, bit)
		}
	case v.Kind() == reflect.String:
		v.SetString("value-" + strconv.FormatInt(seq.signed, 10))
	case v.Kind() == reflect.Bool:
		v.SetBool(seq.signed>>bit&1 == 1)
	case v.CanInt():
		v.SetInt(seq.signed)
	case v.CanUint():
		v.SetUint(seq.unsigned)
	case v.Kind() == reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range v.Len() {
			fillDistinct(t, v.Index(i), seq, bit)
		}
	case v.Kind() == reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillDistinct(t, v.Elem(), seq, bit)
	default:
		require.Fail(t, "値の入れ方を決めていない型がある: "+v.Type().String())
	}
}

func referenceFields(typ reflect.Type, prefix string) []string {
	var out []string
	for field := range typ.Fields() {
		elem := field.Type
		for elem.Kind() == reflect.Array {
			elem = elem.Elem()
		}
		switch elem.Kind() {
		case reflect.Slice, reflect.Map, reflect.Pointer, reflect.Interface, reflect.Func, reflect.Chan:
			out = append(out, prefix+field.Name)
		case reflect.Struct:
			out = append(out, referenceFields(elem, prefix+field.Name+".")...)
		default:
		}
	}
	return out
}
