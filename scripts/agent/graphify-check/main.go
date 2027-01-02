// Package main は、Graphify 出力の Git 追跡と Actions 配布成果物を検査します。
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"go-boilerplate/pkg/xerrors"
)

const (
	// defaultDir は graphify の既定の出力ディレクトリ。上流の既定値（GRAPHIFY_OUT 未設定時）
	// と揃えてある。
	defaultDir = "graphify-out"
	// defaultPin は抽出プロンプトの pin ファイル。
	defaultPin = ".agents/graphify/spec-pin.toml"
	// semanticCache は出力ディレクトリからの、セマンティックキャッシュの相対位置。
	semanticCache = "cache/semantic"
	// fingerprintLength は fingerprint の hex 桁数（graphify の _PROMPT_FP_LEN と同じ）。
	fingerprintLength = 12
	// msgUnreadable は、パスに続けて読み取り失敗を伝える定型句。
	msgUnreadable = " を読み込めません"
)

var requiredArtifactFiles = []string{"graph.json", "metadata.json", "provenance.json"}

// homePrefixes は成果物を生成したマシンのホームディレクトリを表す接頭辞。大文字の `/Users/` を
// 見るので、この API が持つ `/users` のような小文字のパスとは衝突しない。
var homePrefixes = []string{"/Users/", "/home/", "/root/", `C:\Users\`}

// pinLine は pin ファイルの `key = "value"` 行。
var (
	pinLine              = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*"([^"]*)"$`)
	semanticArtifactName = regexp.MustCompile(`^[0-9a-f]{64}\.json$`)
	semanticShardName    = regexp.MustCompile(`^[0-9a-f]{2}$`)
)

var (
	// errUnexpectedTracked は、出力ディレクトリ配下に Git 追跡ファイルがあることを表します。
	errUnexpectedTracked = xerrors.New("tracked file under graphify output")
	// errMachineLocalPath は、成果物がマシン固有の絶対パスを含むことを表す。
	errMachineLocalPath = xerrors.New("machine-local absolute path in graphify artifact")
	// errSpecPinMismatch は、抽出プロンプトの fingerprint が pin と食い違うことを表す。
	errSpecPinMismatch = xerrors.New("extraction prompt fingerprint differs from the pin")
	// errPinInvalidLine は、pin ファイルに代入として解釈できない行があることを表す。
	errPinInvalidLine = xerrors.New("invalid line in the spec pin")
	// errPinDuplicateKey は、pin ファイルで同じキーが二度定義されていることを表す。
	errPinDuplicateKey = xerrors.New("duplicate key in the spec pin")
	// errPinMissingKey は、pin ファイルに必須キーが無いことを表す。
	errPinMissingKey       = xerrors.New("missing key in the spec pin")
	errUnexpectedArtifact  = xerrors.New("unexpected file in graphify distribution artifact")
	errMissingArtifactFile = xerrors.New("graphify distribution artifact is incomplete")
	errMalformedArtifact   = xerrors.New("invalid JSON in graphify distribution artifact")
)

// 判定は run に置き、1:1 のテスト対象にします。
func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], listTracked, os.ReadFile); err != nil {
		log.Fatalf("%v", err)
	}
}

// run は、指定されたモードに応じて Git の追跡対象または配布用の Graphify 成果物を検査します。
func run(
	args []string,
	list func(dir string) ([]string, error),
	read func(name string) ([]byte, error),
) error {
	fs := flag.NewFlagSet("graphify-check", flag.ContinueOnError)
	dir := fs.String("dir", defaultDir, "検査する graphify の出力ディレクトリ")
	pin := fs.String("pin", defaultPin, "抽出プロンプトの pin ファイル")
	spec := fs.String("spec", "", "これから抽出に使う extraction-spec.md（省略時は照合しない）")
	artifact := fs.Bool("artifact", false, "Git の追跡状態を参照せず、配布用ディレクトリを検査する")

	if err := fs.Parse(args); err != nil {
		// ヘルプ要求は失敗ではないので 0 で終える。usage は flag が既に出力している。
		if xerrors.Is(err, flag.ErrHelp) {
			return nil
		}

		return xerrors.Wrap(err, "failed to parse flags")
	}
	fingerprint, err := readPinnedFingerprint(*pin, read)
	if err != nil {
		return err
	}

	if *spec != "" {
		if err := verifySpec(*spec, fingerprint, read); err != nil {
			return err
		}
	}

	if *artifact {
		return verifyArtifact(*dir, fingerprint, read)
	}

	tracked, err := list(*dir)
	if err != nil {
		return xerrors.Wrap(err, "❌ 追跡ファイルを列挙できません")
	}
	if len(tracked) > 0 {
		return xerrors.Wrap(errUnexpectedTracked, fmt.Sprintf("%s の Git 追跡ファイル %d 件（例: %q）", *dir, len(tracked), tracked[0]))
	}

	log.Printf("graphify: %s に Git 追跡ファイルはありません", *dir)

	return nil
}

func verifyArtifact(dir, fingerprint string, read func(string) ([]byte, error)) error {
	files, err := listArtifact(dir, fingerprint)
	if err != nil {
		return err
	}

	for _, file := range files {
		body, err := read(filepath.Join(dir, file))
		if err != nil {
			return xerrors.Wrap(err, file+msgUnreadable)
		}
		if err := verifyArtifactJSON(body); err != nil {
			return xerrors.Wrap(err, file)
		}
	}

	log.Printf("graphify: 配布用成果物 %d ファイルを検査しました", len(files))

	return nil
}

func verifyArtifactJSON(body []byte) error {
	if !json.Valid(body) {
		return errMalformedArtifact
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if xerrors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return xerrors.Wrap(errMalformedArtifact, err.Error())
		}
		if value, isString := token.(string); isString {
			for _, prefix := range homePrefixes {
				if strings.Contains(value, prefix) {
					return errMachineLocalPath
				}
			}
		}
	}
}

func listArtifact(dir, fingerprint string) ([]string, error) {
	var files []string

	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		relative, err := filepath.Rel(dir, file)
		if err != nil {
			return xerrors.Wrap(err, "配布成果物の相対パスを特定できません")
		}

		name := filepath.ToSlash(relative)
		if !allowedArtifactEntry(name, fingerprint, entry.Type()) {
			return xerrors.Wrap(errUnexpectedArtifact, name)
		}
		if !entry.IsDir() {
			files = append(files, name)
		}

		return nil
	})
	if err != nil {
		return nil, xerrors.Wrap(err, "graphify の配布成果物を列挙できません")
	}

	for _, required := range requiredArtifactFiles {
		if !slices.Contains(files, required) {
			return nil, xerrors.Wrap(errMissingArtifactFile, required)
		}
	}

	return files, nil
}

func allowedArtifactEntry(name, fingerprint string, mode fs.FileMode) bool {
	namespace := semanticCache + "/p" + fingerprint
	if mode.IsDir() {
		if shard, inNamespace := strings.CutPrefix(name, namespace+"/"); inNamespace {
			return semanticShardName.MatchString(shard)
		}

		return name == "." || name == "cache" || name == semanticCache || name == namespace
	}
	if !mode.IsRegular() {
		return false
	}
	if slices.Contains(requiredArtifactFiles, name) || name == "manifest.json" {
		return true
	}

	filename, cached := strings.CutPrefix(name, namespace+"/")

	return cached && semanticCacheFile(filename)
}

func semanticCacheFile(name string) bool {
	shard, filename, sharded := strings.Cut(name, "/")
	if !sharded {
		return semanticArtifactName.MatchString(name)
	}

	return semanticArtifactName.MatchString(filename) && strings.HasPrefix(filename, shard) &&
		semanticShardName.MatchString(shard)
}

// verifySpec は、これから抽出に使うプロンプトが pin と同じものかを照合します。
func verifySpec(path, pinned string, read func(name string) ([]byte, error)) error {
	body, err := read(path)
	if err != nil {
		return xerrors.Wrap(err, "❌ "+path+msgUnreadable)
	}

	actual := promptFingerprint(body)
	if actual != pinned {
		return xerrors.Wrap(errSpecPinMismatch, fmt.Sprintf(
			"❌ %s の fingerprint は %s で、pin の %s と一致しません"+
				"（別バージョンの graphify、または別エージェント向けの spec を掴んでいます）",
			path, actual, pinned,
		))
	}

	log.Printf("✅ graphify: 抽出プロンプトは pin と一致します (%s)", pinned)

	return nil
}

// readPinnedFingerprint は、pin ファイルから抽出プロンプトの fingerprint を読みます。
// 読み飛ばしや後勝ちの上書きは、その宣言が「存在しない」あるいは「行順で決まる」状態を
// 警告なく作るため、解釈できない行と重複キーはエラーにします。
func readPinnedFingerprint(path string, read func(name string) ([]byte, error)) (string, error) {
	body, err := read(path)
	if err != nil {
		return "", xerrors.Wrap(err, "❌ "+path+msgUnreadable)
	}

	values := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		matched := pinLine.FindStringSubmatch(line)
		if matched == nil {
			return "", xerrors.Wrap(errPinInvalidLine, fmt.Sprintf("%s の %d 行目: %q", path, lineNo, line))
		}
		if _, duplicate := values[matched[1]]; duplicate {
			return "", xerrors.Wrap(errPinDuplicateKey, fmt.Sprintf("%s の %d 行目: %q", path, lineNo, matched[1]))
		}
		values[matched[1]] = matched[2]
	}
	if err := scanner.Err(); err != nil {
		return "", xerrors.Wrap(err, "❌ "+path+" を読めません")
	}

	fingerprint := values["spec_fingerprint"]
	if fingerprint == "" {
		return "", xerrors.Wrap(errPinMissingKey, path+" に spec_fingerprint がありません")
	}

	return fingerprint, nil
}

// promptFingerprint は、抽出プロンプトの fingerprint を graphify.cache.prompt_fingerprint と
// 同じ規則で求めます。
func promptFingerprint(body []byte) string {
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(strings.Join(lines, "\n"))))

	return hex.EncodeToString(sum[:])[:fingerprintLength]
}

// listTracked は、dir 配下で git が追跡しているパスを昇順で返します。
// index を読むので、まだコミットされていない staged なファイルも対象に入ります。
func listTracked(dir string) ([]string, error) {
	output, err := exec.CommandContext(context.Background(), "git", "ls-files", "-z", "--", dir).Output() //nolint:gosec // 引数は dir のみで、コマンド自体は固定
	if err != nil {
		return nil, xerrors.Wrap(err, "git ls-files "+dir)
	}

	var tracked []string
	// -z 区切りなので、パスに改行を含むファイルでも分割が壊れない。
	for name := range strings.SplitSeq(string(output), "\x00") {
		if name != "" {
			tracked = append(tracked, name)
		}
	}
	sort.Strings(tracked)

	return tracked, nil
}
