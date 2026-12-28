package architest

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// parityFileName は、各 event パッケージが置く対応宣言のファイル名です。
const parityFileName = "payload_parity.yaml"

// buildFuncRe は、payload を組み立てる `func Build<Name>(` にマッチし Name を捕捉します。
var buildFuncRe = regexp.MustCompile(`^func Build(\w+)\(`)

// structOpenRe は、`type <Name> struct {` にマッチし Name を捕捉します。
var structOpenRe = regexp.MustCompile(`^type (\w+) struct \{$`)

// structFieldRe は、gofmt 済み struct の 1 フィールド行にマッチし名前を捕捉します。
var structFieldRe = regexp.MustCompile(`^\t(\w+) +\S`)

// jsonTagRe は、struct タグから JSON 名（オプションを除いた部分）を捕捉します。
var jsonTagRe = regexp.MustCompile(`json:"([^",]+)`)

// payloadParityDoc は、payload_parity.yaml の全体です。
type payloadParityDoc struct {
	Payloads map[string]payloadParityEntry `yaml:"payloads"`
}

// payloadParityEntry は、payload 1 つ分の宣言です。Fields は snapshot のときだけ書きます。
type payloadParityEntry struct {
	Kind   string                      `yaml:"kind"`
	Of     string                      `yaml:"of"`
	Fields map[string]payloadFieldRule `yaml:"fields"`
}

// payloadFieldRule は、集約のフィールド 1 つの扱いです。
// スカラは運ぶ（値は payload の JSON 名）、マッピングは運ばない（omit に理由）を表します。
type payloadFieldRule struct {
	Carried string
	Omit    string
}

// UnmarshalYAML は、スカラ形と `{omit: ...}` 形の両方を受け取ります。
func (r *payloadFieldRule) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		r.Carried = value.Value

		return nil
	}

	var m struct {
		Omit string `yaml:"omit"`
	}
	if err := value.Decode(&m); err != nil {
		return err
	}
	r.Omit = m.Omit

	return nil
}

// collectBuildPayloadNames は、ファイルを読んで payloadNamesFromLines へ渡します。
func collectBuildPayloadNames(path string) ([]string, error) {
	lines, err := readLines(path)
	if err != nil {
		return nil, err
	}

	return payloadNamesFromLines(lines), nil
}

// payloadNamesFromLines は、`func Build<Name>(` から payload 型名を導きます。
// 同じファイルに <Name> の非公開形が在ればそちらを、無ければ <Name> をそのまま採ります。
func payloadNamesFromLines(lines []string) []string {
	declared := map[string]struct{}{}
	for _, line := range lines {
		if m := structOpenRe.FindStringSubmatch(line); m != nil {
			declared[m[1]] = struct{}{}
		}
	}

	names := []string{}
	for _, line := range lines {
		m := buildFuncRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		lower := lowerFirst(m[1])
		if _, ok := declared[lower]; ok {
			names = append(names, lower)

			continue
		}
		names = append(names, m[1])
	}

	return names
}

// lowerFirst は、先頭 1 文字を小文字にします（ASCII の識別子のみを想定します）。
func lowerFirst(s string) string {
	if s == "" {
		return s
	}

	return strings.ToLower(s[:1]) + s[1:]
}

// collectDirPayloadNames は、ディレクトリ内の全 Go ファイルから payload 型名を集めます。
func collectDirPayloadNames(dir string) ([]string, error) {
	paths, err := plainGoFiles(dir)
	if err != nil {
		return nil, err
	}

	names := []string{}
	for _, path := range paths {
		found, rerr := collectBuildPayloadNames(path)
		if rerr != nil {
			return nil, rerr
		}
		names = append(names, found...)
	}
	sort.Strings(names)

	return names, nil
}

// readParityDoc は、ディレクトリの対応宣言を読みます。宣言が無い場合は ok=false を返します。
func readParityDoc(dir string) (payloadParityDoc, bool, error) {
	src, err := pkgfs.OS{}.ReadFile(filepath.Join(dir, parityFileName))
	if err != nil {
		if isNotExist(err) {
			return payloadParityDoc{}, false, nil
		}

		return payloadParityDoc{}, false, err
	}

	var doc payloadParityDoc
	if uerr := yaml.Unmarshal(src, &doc); uerr != nil {
		return payloadParityDoc{}, false, uerr
	}

	return doc, true, nil
}

// lookupAggregateFields は、`<pkg>.<Struct>` 形の写し元から internal/domain 配下の struct を探し、
// gofmt 済み前提でトップレベルのフィールド名を宣言順に返します。
func lookupAggregateFields(root, of string) ([]string, bool, error) {
	pkg, name, ok := strings.Cut(of, ".")
	if !ok {
		return nil, false, nil
	}

	paths, err := plainGoFiles(filepath.Join(root, "internal", "domain", pkg))
	if err != nil {
		return nil, false, err
	}

	for _, path := range paths {
		lines, rerr := readLines(path)
		if rerr != nil {
			return nil, false, rerr
		}
		if fields, found := collectStructFields(lines, name); found {
			return fields, true, nil
		}
	}

	return nil, false, nil
}

// collectStructFields は、`type <name> struct {` から `}` までのフィールド名を返します。
// 埋め込みや複数名宣言のように解析できない行は、黙って読み飛ばさず擬似フィールド名として返し、
// 呼び出し側で未分類として loud に落とします。
func collectStructFields(lines []string, name string) ([]string, bool) {
	open := "type " + name + " struct {"
	fields := []string{}
	inside := false

	for _, line := range lines {
		if !inside {
			inside = line == open

			continue
		}
		if line == "}" {
			return fields, true
		}
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if m := structFieldRe.FindStringSubmatch(line); m != nil {
			fields = append(fields, m[1])

			continue
		}
		fields = append(fields, "<解析できない行: "+strings.TrimSpace(line)+">")
	}

	return nil, false
}

// collectPayloadJSONTags は、payload struct が持つ JSON 名を返します。
func collectPayloadJSONTags(dir, name string) ([]string, error) {
	paths, err := plainGoFiles(dir)
	if err != nil {
		return nil, err
	}

	for _, path := range paths {
		lines, rerr := readLines(path)
		if rerr != nil {
			return nil, rerr
		}
		if tags, found := extractJSONTags(lines, name); found {
			return tags, nil
		}
	}

	return nil, nil
}

// extractJSONTags は、指定 struct のブロック内に現れる JSON 名を集めます。
func extractJSONTags(lines []string, name string) ([]string, bool) {
	open := "type " + name + " struct {"
	tags := []string{}
	inside := false

	for _, line := range lines {
		if !inside {
			inside = line == open

			continue
		}
		if line == "}" {
			return tags, true
		}
		if m := jsonTagRe.FindStringSubmatch(line); m != nil {
			tags = append(tags, m[1])
		}
	}

	return nil, false
}

func Test_payloadNamesFromLines(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルに非公開の型が在ればそちらを payload 名にする", func(t *testing.T) {
			t.Parallel()

			lines := []string{
				"type created struct {",
				"}",
				"func BuildCreated(p *purchase.Purchase) ([]byte, error) {",
			}

			assert.Equal(t, []string{"created"}, payloadNamesFromLines(lines))
		})

		t.Run("非公開の型が無ければ公開名をそのまま採る", func(t *testing.T) {
			t.Parallel()

			lines := []string{
				"type Withdrawn struct {",
				"}",
				"func BuildWithdrawn(u *user.User) ([]byte, error) {",
			}

			assert.Equal(t, []string{"Withdrawn"}, payloadNamesFromLines(lines))
		})

		t.Run("Build で始まらない関数は拾わない", func(t *testing.T) {
			t.Parallel()

			lines := []string{"func WireType(t purchase.EventType) (string, error) {"}

			assert.Empty(t, payloadNamesFromLines(lines))
		})
	})
}

func Test_collectStructFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("宣言順にフィールド名を返す", func(t *testing.T) {
			t.Parallel()

			lines := []string{
				"type Thing struct {",
				"\tid   uuid.UUID",
				"\tname string",
				"}",
			}

			fields, found := collectStructFields(lines, "Thing")

			assert.True(t, found)
			assert.Equal(t, []string{"id", "name"}, fields)
		})

		t.Run("空行とコメント行は読み飛ばす", func(t *testing.T) {
			t.Parallel()

			lines := []string{
				"type Thing struct {",
				"\t// id は識別子です。",
				"",
				"\tid uuid.UUID",
				"}",
			}

			fields, found := collectStructFields(lines, "Thing")

			assert.True(t, found)
			assert.Equal(t, []string{"id"}, fields)
		})

		t.Run("解析できない行は擬似フィールドとして返し、未分類として落とさせる", func(t *testing.T) {
			t.Parallel()

			// 埋め込みや複数名宣言を黙って読み飛ばすと、走査が縮んだことに気づけなくなる。
			lines := []string{
				"type Thing struct {",
				"\tembedded.Base",
				"\ta, b int",
				"}",
			}

			fields, found := collectStructFields(lines, "Thing")

			assert.True(t, found)
			assert.Equal(t, []string{
				"<解析できない行: embedded.Base>",
				"<解析できない行: a, b int>",
			}, fields)
		})

		t.Run("目当ての struct が無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, found := collectStructFields([]string{"type Other struct {", "}"}, "Thing")

			assert.False(t, found)
		})
	})
}

func Test_extractJSONTags(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("オプション付きのタグは名前だけを採る", func(t *testing.T) {
			t.Parallel()

			lines := []string{
				"type created struct {",
				"\tPurchaseID string `json:\"purchaseId\"`",
				"\tCouponID   *string `json:\"couponId,omitempty\"`",
				"}",
			}

			tags, found := extractJSONTags(lines, "created")

			assert.True(t, found)
			assert.Equal(t, []string{"purchaseId", "couponId"}, tags)
		})

		t.Run("名前を持たないタグは JSON 名として拾わない", func(t *testing.T) {
			t.Parallel()

			// `json:",omitempty"` はフィールド名をそのまま使う慣用形で、名前は書かれていない。
			// `json:"-"` は出力しない宣言。どちらも「運ぶと宣言できる名前」ではない。
			lines := []string{
				"type created struct {",
				"\tKept    string `json:\"kept\"`",
				"\tImplied string `json:\",omitempty\"`",
				"\tHidden  string `json:\"-\"`",
				"}",
			}

			tags, found := extractJSONTags(lines, "created")

			assert.True(t, found)
			assert.Equal(t, []string{"kept", "-"}, tags)
		})

		t.Run("目当ての struct が無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, found := extractJSONTags([]string{"type other struct {", "}"}, "created")

			assert.False(t, found)
		})
	})
}

func Test_lookupAggregateFields(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("集約 struct のフィールドを宣言順で返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeDomainStruct(t, root, "omicron", "\tid   string\n\tname string\n")

			fields, ok, err := lookupAggregateFields(root, "omicron.Thing")

			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, []string{"id", "name"}, fields)
		})

		t.Run("パッケージ名と struct 名に割れない指定は見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, ok, err := lookupAggregateFields(t.TempDir(), "Thing")

			require.NoError(t, err)
			assert.False(t, ok)
		})

		t.Run("domain パッケージが無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()

			_, ok, err := lookupAggregateFields(t.TempDir(), "nosuchpkg.Thing")

			require.NoError(t, err)
			assert.False(t, ok)
		})

		t.Run("パッケージはあるが struct が無ければ見つからないと返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeDomainStruct(t, root, "pi", "\tid string\n")

			_, ok, err := lookupAggregateFields(root, "pi.Missing")

			require.NoError(t, err)
			assert.False(t, ok)
		})
	})
}

func Test_payloadFieldRule_UnmarshalYAML(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スカラは運ぶ JSON 名として読む", func(t *testing.T) {
			t.Parallel()

			var doc payloadParityDoc
			require.NoError(t, yaml.Unmarshal([]byte(
				"payloads:\n  created:\n    kind: snapshot\n    fields:\n      id: purchaseId\n",
			), &doc))

			rule := doc.Payloads["created"].Fields["id"]
			assert.Equal(t, "purchaseId", rule.Carried)
			assert.Empty(t, rule.Omit)
		})

		t.Run("マッピングは omit の理由として読む", func(t *testing.T) {
			t.Parallel()

			var doc payloadParityDoc
			require.NoError(t, yaml.Unmarshal([]byte(
				"payloads:\n  created:\n    kind: snapshot\n    fields:\n      statusID:\n        omit: 内部 FK\n",
			), &doc))

			rule := doc.Payloads["created"].Fields["statusID"]
			assert.Empty(t, rule.Carried)
			assert.Equal(t, "内部 FK", rule.Omit)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("スカラでもマッピングでもない値はエラーにする", func(t *testing.T) {
			t.Parallel()

			var doc payloadParityDoc
			err := yaml.Unmarshal([]byte(
				"payloads:\n  created:\n    kind: snapshot\n    fields:\n      id:\n        - a\n        - b\n",
			), &doc)

			require.Error(t, err)
		})
	})
}
