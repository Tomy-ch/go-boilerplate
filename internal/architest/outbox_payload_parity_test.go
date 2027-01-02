package architest

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	pkgfs "go-boilerplate/pkg/fs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// usecaseRoot は、event パッケージを探す起点です。
const usecaseRoot = "internal/usecase"

// domainStructName は、陽性対照が書く集約 struct の名前です。
// 宣言の `of:` が指す先を 1 つに固定しておくと、テストの読み手は名前ではなく形に集中できます。
const domainStructName = "Thing"

// TestOutboxPayloadParity は、outbox の payload と、その写し元となる集約との対応が
// 宣言されていることを機械検証します。
//
// 集約にフィールドが増えたとき、payload 側は黙って古いままになれます。#1473 では
// 課税の基礎を値引き後へ変えたのに purchase.created.v1 が値引き額を運ばず、購読側で
// subtotal + tax + shipping が total と一致しない payload が出荷されました。これを
// 落とすのがこの検査です。
//
// 「自己完結」を名乗るだけでは判別式になりません。8 payload はすべてそう名乗りますが、
// 状態を運ぶもの（snapshot）と、起きた事実と識別子だけを運ぶもの（notification）が
// 混ざっており、後者が集約の全フィールドを持たないのは正しい姿です。そこで各 payload に
// 種別を宣言させ、snapshot に限って集約の全フィールドが「運ぶ / 運ばない（理由つき）」に
// 分類されていることを課します（ADR-0058 (outbox-payload-kinds-and-parity-declaration)）。
//
// 突き合わせる集合と、各方向が捕まえる間違いは次のとおりです。
//
//	X: internal/usecase/**/event/ で Build* を持つディレクトリ
//	Y: payload_parity.yaml を持つディレクトリ
//	  X ⊆ Y … event パッケージを書いたが宣言していない（この検査が在る理由）
//	  Y ⊆ X … 宣言だけが孤立している（走査が黙って縮んだときに落ちる側）
//	P: Build* から導く payload 型名 / D: 宣言のキー
//	  P ⊆ D … payload を足したが宣言していない
//	  D ⊆ P … 消えた payload の宣言が残っている
//	F: snapshot の写し元 struct のフィールド / K: 宣言の分類キー
//	  F ⊆ K … 集約が増えたのに分類されていない（#1473 の形）
//	  K ⊆ F … 集約から消えたフィールドの宣言が残っている
//
// 対象 0 件は許容します（sample API 撤去後は event パッケージごと消えるため、
// ここに canary は置けません。internal/architest/README.md の Notes を参照）。
// この許容の代償として、**実ツリーの走査が縮退して 0 件になった場合と、本当に
// 対象が無い場合を、このテストは区別しません。** 下の陽性対照と Test_collect* が
// 固定するのは走査ロジックであって、実ツリーを歩く経路そのものではありません
// （README はその walk を「認識すべき構文の形を持たない」として viewpoint の外に置いています）。
func TestOutboxPayloadParity(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての event パッケージが対応を宣言し、宣言が実物と一致する", func(t *testing.T) {
			t.Parallel()

			violations, err := collectOutboxPayloadParityViolations(moduleRoot(t))
			require.NoError(t, err)
			assert.Empty(t, violations,
				"outbox payload と集約の対応宣言が実物とずれている。"+
					"payload_parity.yaml を実物へ合わせるか、集約に増えたフィールドの扱いを宣言すること"+
					"（ADR-0058 (outbox-payload-kinds-and-parity-declaration)）")
		})

		t.Run("event パッケージが 1 つも無いツリーは違反なしで通す", func(t *testing.T) {
			t.Parallel()

			// sample API 撤去後は internal/usecase ごと消えるため、対象 0 件は正常。
			// 走査が黙って空になる縮退のほうは Test_collect* が受け持つ。
			violations, err := collectOutboxPayloadParityViolations(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, violations)
		})

		t.Run("宣言の無い event パッケージを検出する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "alpha", "package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/alpha/event: payload_parity.yaml が無い（payload: Opened）",
			}, violations)
		})

		t.Run("宣言から漏れた集約フィールドを検出する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "beta",
				"package event\n\ntype opened struct {\n\tID string `json:\"id\"`\n}\n\n"+
					"func BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "beta", "payloads:\n  opened:\n    kind: snapshot\n    of: beta.Thing\n    fields:\n      id: id\n")
			writeDomainStruct(t, root, "beta", "\tid   string\n\tname string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/beta/event/payload_parity.yaml: opened: 集約 beta.Thing のフィールド name が未分類",
			}, violations)
		})

		t.Run("notification は集約の全フィールドを持たなくても違反にしない", func(t *testing.T) {
			t.Parallel()

			// 起きた事実と識別子だけを運ぶのが notification の正しい姿なので、
			// フィールド並列の対象から外れることを carve-out として固定する。
			root := t.TempDir()
			writeEventPackage(t, root, "delta",
				"package event\n\ntype closed struct {\n\tID string `json:\"id\"`\n}\n\n"+
					"func BuildClosed(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "delta", "payloads:\n  closed:\n    kind: notification\n    of: delta.Thing\n")
			writeDomainStruct(t, root, "delta", "\tid   string\n\tname string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Empty(t, violations)
		})

		t.Run("複数 payload のうち一部の宣言漏れを検出する", func(t *testing.T) {
			t.Parallel()

			// 宣言ファイルごと欠けている場合は readParityDoc が早期に返すため、
			// 集合の差分そのものはこのケースでしか通らない。
			root := t.TempDir()
			writeEventPackage(t, root, "epsilon",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n"+
					"\nfunc BuildClosed(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "epsilon", "payloads:\n  Opened:\n    kind: notification\n    of: epsilon.Thing\n")
			writeDomainStruct(t, root, "epsilon", "\tid string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/epsilon/event/payload_parity.yaml: payload Closed が宣言されていない",
			}, violations)
		})

		t.Run("Build 関数の無い宣言を検出する", func(t *testing.T) {
			t.Parallel()

			// 走査が黙って縮んだときに loud に落ちるのはこの向き。
			root := t.TempDir()
			writeEventPackage(t, root, "zeta",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "zeta",
				"payloads:\n  Opened:\n    kind: notification\n    of: zeta.Thing\n"+
					"  Removed:\n    kind: notification\n    of: zeta.Thing\n")
			writeDomainStruct(t, root, "zeta", "\tid string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/zeta/event/payload_parity.yaml: 宣言 Removed に対応する Build 関数が無い",
			}, violations)
		})

		t.Run("集約から消えたフィールドの宣言が残っていることを検出する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "eta",
				"package event\n\ntype opened struct {\n\tID string `json:\"id\"`\n}\n\n"+
					"func BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "eta",
				"payloads:\n  opened:\n    kind: snapshot\n    of: eta.Thing\n"+
					"    fields:\n      id: id\n      gone:\n        omit: 使われていない\n")
			writeDomainStruct(t, root, "eta", "\tid string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/eta/event/payload_parity.yaml: opened: 宣言 gone は集約 eta.Thing に無い",
			}, violations)
		})

		t.Run("テストファイルに書かれた Build 関数は走査対象にしない", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			dir := filepath.Join(root, usecaseRoot, "theta", "event")
			require.NoError(t, pkgfs.OS{}.MkdirAll(dir, 0o750))
			require.NoError(t, pkgfs.OS{}.WriteFile(
				filepath.Join(dir, "theta_event_test.go"),
				[]byte("package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n"),
				0o600,
			))

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Empty(t, violations)
		})

		t.Run("複数の違反が安定した順序でまとめて返る", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "iota",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeEventPackage(t, root, "kappa",
				"package event\n\nfunc BuildClosed(x int) ([]byte, error) { return nil, nil }\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/iota/event: payload_parity.yaml が無い（payload: Opened）",
				"internal/usecase/kappa/event: payload_parity.yaml が無い（payload: Closed）",
			}, violations)
		})

		t.Run("写し元の集約が見つからない宣言を検出する", func(t *testing.T) {
			t.Parallel()

			// of: のタイプミスを黙って通すと、そのフィールド分類は誰にも突き合わされない。
			root := t.TempDir()
			writeEventPackage(t, root, "lambda",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "lambda", "payloads:\n  Opened:\n    kind: notification\n    of: lambda.Missing\n")
			writeDomainStruct(t, root, "lambda", "\tid string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/lambda/event/payload_parity.yaml: Opened: 写し元 lambda.Missing が見つからない",
			}, violations)
		})

		t.Run("既知でない kind を検出する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "mu",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "mu", "payloads:\n  Opened:\n    kind: shapshot\n    of: mu.Thing\n")
			writeDomainStruct(t, root, "mu", "\tid string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				`internal/usecase/mu/event/payload_parity.yaml: Opened: kind は snapshot か notification のどちらかにすること（実際: "shapshot"）`,
			}, violations)
		})

		t.Run("壊れた宣言ファイルはエラーとして返す", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "nu",
				"package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "nu", "payloads:\n  Opened:\n   - これは対応表ではない\n")

			_, err := collectOutboxPayloadParityViolations(root)

			require.Error(t, err)
		})

		t.Run("宣言が運ぶと言う JSON 名が payload に無いことを検出する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeEventPackage(t, root, "gamma",
				"package event\n\ntype opened struct {\n\tID string `json:\"id\"`\n}\n\n"+
					"func BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			writeParityYAML(t, root, "gamma",
				"payloads:\n  opened:\n    kind: snapshot\n    of: gamma.Thing\n"+
					"    fields:\n      id: id\n      name: fullName\n")
			writeDomainStruct(t, root, "gamma", "\tid   string\n\tname string\n")

			violations, err := collectOutboxPayloadParityViolations(root)
			require.NoError(t, err)
			assert.Equal(t, []string{
				"internal/usecase/gamma/event/payload_parity.yaml: opened: 運ぶと宣言した fullName が payload の JSON タグに無い",
			}, violations)
		})
	})
}

// writeEventPackage は、陽性対照用に internal/usecase/<agg>/event/<agg>_event.go を書きます。
func writeEventPackage(t *testing.T, root, agg, src string) {
	t.Helper()

	dir := filepath.Join(root, usecaseRoot, agg, "event")
	require.NoError(t, pkgfs.OS{}.MkdirAll(dir, 0o750))
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, agg+"_event.go"), []byte(src), 0o600))
}

// writeParityYAML は、陽性対照用に対応宣言を書きます。
func writeParityYAML(t *testing.T, root, agg, src string) {
	t.Helper()

	path := filepath.Join(root, usecaseRoot, agg, "event", parityFileName)
	require.NoError(t, pkgfs.OS{}.WriteFile(path, []byte(src), 0o600))
}

// writeDomainStruct は、陽性対照用に internal/domain/<pkg>/<pkg>.go へ集約 struct を書きます。
func writeDomainStruct(t *testing.T, root, pkg, fields string) {
	t.Helper()

	dir := filepath.Join(root, "internal", "domain", pkg)
	require.NoError(t, pkgfs.OS{}.MkdirAll(dir, 0o750))
	src := "package " + pkg + "\n\ntype " + domainStructName + " struct {\n" + fields + "}\n"
	require.NoError(t, pkgfs.OS{}.WriteFile(filepath.Join(dir, pkg+".go"), []byte(src), 0o600))
}

// collectOutboxPayloadParityViolations は、root 配下の event パッケージを走査して違反を集めます。
// 戻り値はソート済みで、同じツリーからは常に同じ並びになります。
func collectOutboxPayloadParityViolations(root string) ([]string, error) {
	dirs, err := collectEventPackages(root)
	if err != nil {
		return nil, err
	}

	violations := []string{}
	for _, dir := range dirs {
		found, verr := verifyEventPackage(root, dir)
		if verr != nil {
			return nil, verr
		}
		violations = append(violations, found...)
	}
	sort.Strings(violations)

	return violations, nil
}

// collectEventPackages は、`func Build*` を持つ event パッケージのディレクトリを返します。
func collectEventPackages(root string) ([]string, error) {
	base := filepath.Join(root, usecaseRoot)
	dirs := map[string]struct{}{}

	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if isNotExist(walkErr) {
				return filepath.SkipAll
			}

			return walkErr
		}
		if d.IsDir() || !isPlainGoFile(path) || filepath.Base(filepath.Dir(path)) != "event" {
			return nil
		}

		names, rerr := collectBuildPayloadNames(path)
		if rerr != nil {
			return rerr
		}
		if len(names) > 0 {
			dirs[filepath.Dir(path)] = struct{}{}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(dirs))
	for d := range dirs {
		out = append(out, d)
	}
	sort.Strings(out)

	return out, nil
}

// verifyEventPackage は、1 つの event パッケージについて宣言と実物を突き合わせます。
func verifyEventPackage(root, dir string) ([]string, error) {
	rel := repoRelative(root, dir)

	payloads, err := collectDirPayloadNames(dir)
	if err != nil {
		return nil, err
	}

	doc, ok, err := readParityDoc(dir)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []string{fmt.Sprintf("%s: %s が無い（payload: %s）", rel, parityFileName, strings.Join(payloads, ", "))}, nil
	}

	violations := diffPayloadNames(rel, payloads, doc)
	for _, name := range payloads {
		entry, declared := doc.Payloads[name]
		if !declared {
			continue
		}
		found, eerr := verifyPayloadEntry(root, dir, name, entry)
		if eerr != nil {
			return nil, eerr
		}
		violations = append(violations, found...)
	}

	return violations, nil
}

// diffPayloadNames は、実在する payload と宣言されている payload の双方向の差を違反にします。
func diffPayloadNames(rel string, payloads []string, doc payloadParityDoc) []string {
	declared := map[string]struct{}{}
	for name := range doc.Payloads {
		declared[name] = struct{}{}
	}

	violations := []string{}
	for _, name := range payloads {
		if _, ok := declared[name]; !ok {
			violations = append(violations, fmt.Sprintf("%s/%s: payload %s が宣言されていない", rel, parityFileName, name))
		}
		delete(declared, name)
	}
	for name := range declared {
		violations = append(violations, fmt.Sprintf("%s/%s: 宣言 %s に対応する Build 関数が無い", rel, parityFileName, name))
	}

	return violations
}

// verifyPayloadEntry は、宣言 1 件を実物へ突き合わせます。
func verifyPayloadEntry(root, dir, name string, entry payloadParityEntry) ([]string, error) {
	rel := repoRelative(root, dir) + "/" + parityFileName

	fields, ok, err := lookupAggregateFields(root, entry.Of)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []string{fmt.Sprintf("%s: %s: 写し元 %s が見つからない", rel, name, entry.Of)}, nil
	}

	switch entry.Kind {
	case "notification":
		return nil, nil
	case "snapshot":
		tags, terr := collectPayloadJSONTags(dir, name)
		if terr != nil {
			return nil, terr
		}

		return verifySnapshotFields(rel, name, entry, fields, tags), nil
	default:
		msg := fmt.Sprintf("%s: %s: kind は snapshot か notification のどちらかにすること（実際: %q）", rel, name, entry.Kind)

		return []string{msg}, nil
	}
}

// verifySnapshotFields は、snapshot の分類が集約の全フィールドを覆い、
// 運ぶと宣言した JSON 名が payload に実在することを確かめます。
func verifySnapshotFields(rel, name string, entry payloadParityEntry, fields, tags []string) []string {
	rules := entry.Fields
	violations := []string{}

	tagSet := map[string]struct{}{}
	for _, tag := range tags {
		tagSet[tag] = struct{}{}
	}

	remaining := map[string]struct{}{}
	for field := range rules {
		remaining[field] = struct{}{}
	}

	for _, field := range fields {
		rule, declared := rules[field]
		if !declared {
			violations = append(violations, fmt.Sprintf("%s: %s: 集約 %s のフィールド %s が未分類", rel, name, entry.Of, field))

			continue
		}
		delete(remaining, field)
		violations = append(violations, verifyFieldRule(rel, name, field, rule, tagSet)...)
	}

	for field := range remaining {
		violations = append(violations, fmt.Sprintf("%s: %s: 宣言 %s は集約 %s に無い", rel, name, field, entry.Of))
	}

	return violations
}

// verifyFieldRule は、1 フィールドの宣言が実物と噛み合っているかを確かめます。
func verifyFieldRule(rel, name, field string, rule payloadFieldRule, tagSet map[string]struct{}) []string {
	if rule.Carried == "" && strings.TrimSpace(rule.Omit) == "" {
		return []string{fmt.Sprintf("%s: %s: %s は運ぶ JSON 名か omit の理由のどちらかを書くこと", rel, name, field)}
	}
	if rule.Carried == "" {
		return nil
	}
	if _, ok := tagSet[rule.Carried]; !ok {
		return []string{fmt.Sprintf("%s: %s: 運ぶと宣言した %s が payload の JSON タグに無い", rel, name, rule.Carried)}
	}

	return nil
}

func Test_verifyFieldRule(t *testing.T) {
	t.Parallel()

	tags := map[string]struct{}{"orderedAt": {}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("運ぶ宣言の JSON 名が payload に在れば違反にしない", func(t *testing.T) {
			t.Parallel()

			rule := payloadFieldRule{Carried: "orderedAt"}

			assert.Empty(t, verifyFieldRule("f", "created", "orderedAt", rule, tags))
		})

		t.Run("理由のある omit は違反にしない", func(t *testing.T) {
			t.Parallel()

			rule := payloadFieldRule{Omit: "作成時点では常に未設定"}

			assert.Empty(t, verifyFieldRule("f", "created", "paidAt", rule, tags))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("運ぶと言いながら payload に JSON 名が無ければ違反にする", func(t *testing.T) {
			t.Parallel()

			rule := payloadFieldRule{Carried: "missing"}

			assert.Equal(t, []string{
				"f: created: 運ぶと宣言した missing が payload の JSON タグに無い",
			}, verifyFieldRule("f", "created", "code", rule, tags))
		})

		t.Run("理由の無い omit は違反にする", func(t *testing.T) {
			t.Parallel()

			rule := payloadFieldRule{Omit: "   "}

			assert.Equal(t, []string{
				"f: created: paidAt は運ぶ JSON 名か omit の理由のどちらかを書くこと",
			}, verifyFieldRule("f", "created", "paidAt", rule, tags))
		})
	})
}

func Test_diffPayloadNames(t *testing.T) {
	t.Parallel()

	doc := payloadParityDoc{Payloads: map[string]payloadParityEntry{"created": {Kind: "snapshot"}}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("実在と宣言が一致していれば違反にしない", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, diffPayloadNames("e", []string{"created"}, doc))
		})

		t.Run("宣言に無い payload を検出する", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []string{
				"e/payload_parity.yaml: payload paid が宣言されていない",
			}, diffPayloadNames("e", []string{"created", "paid"}, doc))
		})

		t.Run("実体の無い宣言を検出する", func(t *testing.T) {
			t.Parallel()

			// 走査が黙って縮んだときに loud に落ちるのはこの向き。
			assert.Equal(t, []string{
				"e/payload_parity.yaml: 宣言 created に対応する Build 関数が無い",
			}, diffPayloadNames("e", nil, doc))
		})
	})
}

func Test_collectEventPackages(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("event ディレクトリの Build 関数だけを拾う", func(t *testing.T) {
			t.Parallel()

			// event 以外にも Build* を持つ関数は在る（例: usecase 直下の BuildReferenceAmount）ので、
			// ディレクトリ名での絞り込みが効いていることを単独で固定する。
			root := t.TempDir()
			writeEventPackage(t, root, "rho", "package event\n\nfunc BuildOpened(x int) ([]byte, error) { return nil, nil }\n")
			other := filepath.Join(root, usecaseRoot, "rho")
			require.NoError(t, pkgfs.OS{}.WriteFile(
				filepath.Join(other, "rho_usecase.go"),
				[]byte("package rho\n\nfunc BuildSomething(x int) ([]byte, error) { return nil, nil }\n"),
				0o600,
			))

			dirs, err := collectEventPackages(root)

			require.NoError(t, err)
			assert.Equal(t, []string{filepath.Join(root, usecaseRoot, "rho", "event")}, dirs)
		})

		t.Run("走査の起点が無いツリーは空で返す", func(t *testing.T) {
			t.Parallel()

			dirs, err := collectEventPackages(t.TempDir())

			require.NoError(t, err)
			assert.Empty(t, dirs)
		})
	})
}
