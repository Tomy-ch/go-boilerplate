package main

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	sampleMakeTarget = "setup-remove-sample-api"

	ownDeletionNote = "（登録外の削除には、撤去の後に自分で消したファイルも含まれ得ます）"

	blank = `\s\v\p{Zs}\x{2028}\x{2029}\x{FEFF}`
)

var (
	errBaseCommit = xerrors.New("撤去の記録に、撤去の前の commit がありません")
	errModule     = xerrors.New("go.mod に module の行がありません")
	errRenumbered = xerrors.New("撤去の記録の renumbered に、欠けた項目があります")
	errResidues   = xerrors.New("撤去の記録の residues が空か、空の語を含みます")
	errSnapshot   = xerrors.New("撤去の記録の registeredPaths が空か、空のパスを含みます")

	commitHash    = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
	migrationFile = regexp.MustCompile(`^([0-9]+)_.+\.(up|down)\.sql$`)

	moduleLine = regexp.MustCompile(`(?m)^module[ \t]+"?([^"\s]+)`)

	fileRef = regexp.MustCompile(`\$ref:[` + blank + `]*["']?([^"'` + blank + `]+)`)

	// 利用者が自分の operation から参照するために残す汎用の定義。撤去した直後は参照が無くてよい。
	// 足すのは、openapi/components/schemas/README.md が汎用と宣言しているものだけ。登録漏れを黙らせるためには使わない。
	keptComponents = []string{
		"openapi/components/schemas/BearerAuth.yaml",
		"openapi/components/schemas/BearerAuthRegistration.yaml",
		"openapi/components/schemas/errors/",
		"openapi/components/schemas/PaginationMetadataResponse.yaml",
		"openapi/components/schemas/CursorPaginationMetadataResponse.yaml",
	}
)

type deletions struct {
	registered []string
	actual     []string
}

// record は、撤去の道具が残した記録。
type record struct {
	RegisteredPaths []string      `json:"registeredPaths"`
	Residues        []string      `json:"residues"`
	Renumbered      []renumbering `json:"renumbered"`
	BaseCommit      string        `json:"baseCommit"`
	MissingBefore   []string      `json:"missingBefore"`
	AddedBefore     []string      `json:"addedBefore"`
}

type renumbering struct {
	From   string `json:"from"`
	To     string `json:"to"`
	SHA256 string `json:"sha256"`
}

type evidence struct {
	registered []string
	renumbered []renumbering
	digest     func(rel string) string
	migrations []string
	exists     func(rel string) bool
	deleted    []string
	missing    []string // 撤去を始める前から無かったパス
	makeHelp   string
	dangling   []string
	components []string
	reachable  map[string]bool
}

func findFailures(found evidence) []string {
	return slices.Concat(
		findUnremoved(found.registered, found.exists),
		findUnregisteredDeletions(deletions{registered: expectedDeletions(found), actual: found.deleted}),
		findLostMigrations(found.renumbered, found.digest),
		findNumberingGaps(found.migrations),
		findLeftoverMakeTarget(found.makeHelp),
		findDanglingReferences(found.dangling),
		findOrphans(found.components, found.reachable),
	)
}

// parseSnapshot は、撤去の記録を読み取る。空の一覧を通すと、何も照合せずに合格してしまう。
func parseSnapshot(content []byte) (record, error) {
	var snapshot record
	if err := json.Unmarshal(content, &snapshot); err != nil {
		return record{}, xerrors.Wrap(err, "撤去の記録を読めません")
	}

	if len(snapshot.RegisteredPaths) == 0 || slices.Contains(snapshot.RegisteredPaths, "") {
		return record{}, errSnapshot
	}

	if len(snapshot.Residues) == 0 || slices.ContainsFunc(snapshot.Residues, func(word string) bool { return strings.TrimSpace(word) == "" }) {
		return record{}, errResidues
	}

	if slices.ContainsFunc(snapshot.Renumbered, func(item renumbering) bool { return item.From == "" || item.To == "" || item.SHA256 == "" }) {
		return record{}, errRenumbered
	}

	if !commitHash.MatchString(snapshot.BaseCommit) {
		return record{}, errBaseCommit
	}

	return snapshot, nil
}

func findUnremoved(registered []string, exists func(rel string) bool) []string {
	var failures []string

	for _, rel := range registered {
		if exists(rel) {
			failures = append(failures, "未削除の登録パス: "+rel)
		}
	}

	return failures
}

func findUnregisteredDeletions(found deletions) []string {
	var failures []string

	for _, rel := range found.actual {
		if !slices.ContainsFunc(found.registered, func(known string) bool {
			return rel == known || strings.HasPrefix(rel, known+"/")
		}) {
			failures = append(failures, "登録外の削除を検出: "+rel)
		}
	}

	if len(failures) > 0 {
		failures = append(failures, ownDeletionNote)
	}

	return failures
}

// expectedDeletions は、消えていてよいパスを返す。番号を詰めたファイルは、元の名前が消えて見える。
func expectedDeletions(found evidence) []string {
	expected := slices.Concat(found.registered, found.missing)
	for _, item := range found.renumbered {
		expected = append(expected, item.From)
	}

	return expected
}

func findLostMigrations(renumbered []renumbering, digest func(rel string) string) []string {
	var failures []string

	for _, item := range renumbered {
		if digest(item.To) != item.SHA256 {
			failures = append(failures, "番号を詰めたファイルが無いか、中身が違います: "+item.From+" -> "+item.To)
		}
	}

	return failures
}

// findNumberingGaps は、マイグレーションの番号が up と down のどちらでも 1 から 1 つずつ続くかを見る。
func findNumberingGaps(migrations []string) []string {
	versions := map[string][]int{"up": nil, "down": nil}

	for _, name := range migrations {
		if matched := migrationFile.FindStringSubmatch(name); matched != nil {
			version, _ := strconv.Atoi(matched[1])
			versions[matched[2]] = append(versions[matched[2]], version)
		}
	}

	var failures []string

	for _, direction := range []string{"up", "down"} {
		slices.Sort(versions[direction])

		for i, version := range versions[direction] {
			if version != i+1 {
				failures = append(failures, fmt.Sprintf("%s のマイグレーションの番号が 1 から続いていません: %v", direction, versions[direction]))

				break
			}
		}
	}

	if len(versions["up"]) != len(versions["down"]) {
		failures = append(failures, fmt.Sprintf("マイグレーションの up と down の数が違います: %d と %d", len(versions["up"]), len(versions["down"])))
	}

	return failures
}

func findLeftoverMakeTarget(help string) []string {
	if strings.Contains(help, sampleMakeTarget) {
		return []string{"make ターゲット " + sampleMakeTarget + " が残っています"}
	}

	return nil
}

func findDanglingReferences(dangling []string) []string {
	if len(dangling) == 0 {
		return nil
	}

	return []string{"残留サンプル参照:\n" + strings.Join(dangling, "\n")}
}

// isSearched は、rel が残留を探す Go のソースかを返す。CI は撤去した後にすべてを作り直すわけではないので、生成物とテストは除く。
func isSearched(rel string) bool {
	return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") && !strings.HasSuffix(rel, ".gen.go")
}

func parseModule(goMod string) (string, error) {
	matched := moduleLine.FindStringSubmatch(goMod)
	if matched == nil {
		return "", errModule
	}

	return matched[1], nil
}

// withoutModule は、自分のパッケージの import からモジュール名を落とす。モジュール名が探す語を含むと、残した import が全部当たる。
func withoutModule(content, module string) string {
	return strings.ReplaceAll(content, `"`+module+`/`, `"`)
}

func matchResidues(rel, content string, residues []string) []string {
	var hits []string

	number := 0

	for line := range strings.Lines(content) {
		number++

		folded := strings.ToLower(line)
		if slices.ContainsFunc(residues, func(word string) bool { return strings.Contains(folded, strings.ToLower(word)) }) {
			hits = append(hits, fmt.Sprintf("%s:%d:%s", rel, number, strings.TrimRight(line, "\r\n")))
		}
	}

	return hits
}

func findOrphans(components []string, reachable map[string]bool) []string {
	var failures []string

	for _, rel := range components {
		kept := slices.ContainsFunc(keptComponents, func(prefix string) bool { return strings.HasPrefix(rel, prefix) })
		if !kept && !reachable[rel] {
			failures = append(failures, "撤去後に孤立した定義: "+rel+"（撤去対象への登録漏れ）")
		}
	}

	return failures
}

func extractFileRefs(content string) []string {
	var refs []string

	for _, matched := range fileRef.FindAllStringSubmatch(content, -1) {
		if target, _, _ := strings.Cut(matched[1], "#"); target != "" {
			refs = append(refs, target)
		}
	}

	return refs
}

func reachableFiles(entrypoint string, refsOf func(rel string) ([]string, error)) (map[string]bool, error) {
	reachable := map[string]bool{entrypoint: true}

	for queue := []string{entrypoint}; len(queue) > 0; queue = queue[1:] {
		refs, err := refsOf(queue[0])
		if err != nil {
			return nil, err
		}

		for _, ref := range refs {
			target := path.Join(path.Dir(queue[0]), ref)
			if !reachable[target] {
				reachable[target] = true
				queue = append(queue, target)
			}
		}
	}

	return reachable, nil
}
