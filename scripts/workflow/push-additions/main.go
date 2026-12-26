// Package main は、これから push する commit が足した行を、秘密の検査に渡すツール。
//
//	push-additions -remote origin -- <検査のコマンド>
//
// 作業ツリーの検査では、ある commit で入れて後の commit で消した秘密が見つからない。push すると
// 途中の commit も公開されるので、commit ごとに足した行を見る必要がある。
//
// 足した行は tar にして、検査のコマンドの標準入力へ渡す。秘密かもしれない値を、ホストのファイルに
// 残さないためである。tar の中の名前は `<commit>:<パス>` で、行番号は元のファイルに合わせる。gitleaks が
// 履歴の検査で使う識別子（`<commit>:<パス>:<規則>:<行>`）と同じになり、.gitleaks.toml の除外と
// .gitleaksignore の commit 付きの行がそのまま効く。
//
// 壊れ方が「何も検査しなくなる」方向に出るため、範囲を決められないときや git が失敗したときは、
// 検査のコマンドを呼ばずにエラーで終える。
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	// pushRefFields は、git が pre-push の標準入力に渡す 1 行の項目数
	// （手元の参照、手元の commit、remote の参照、remote の commit）。
	pushRefFields = 4
	// commitPrefix は、git log の出力で commit の始まりを表す行の接頭辞。
	commitPrefix = "commit:"

	fileMode = 0o600
)

var (
	errNoRemote     = xerrors.New("unknown remote")
	errNoCommand    = xerrors.New("no scan command after --")
	errScan         = xerrors.New("secret scan of the pushed commits failed")
	errMalformedRef = xerrors.New("malformed pre-push line")
	errGitLog       = xerrors.New("git log failed")
	errPatch        = xerrors.New("unexpected git log output")

	objectID   = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
	hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
)

// additionWriter は、git log の差分を読みながら、足された行を commit とパスごとに tar へ書きます。
type additionWriter struct {
	archive *tar.Writer
	commits int
	files   int

	commit string
	path   string
	// oldLeft と newLeft は、いまの塊で残っている行数。どちらも 0 の間は見出しを読んでいる。
	oldLeft, newLeft int
	// line は、いまのファイルへ次に書く行の番号。
	line int
	body bytes.Buffer
}

// main は 1:1 テスト規約の対象外で分岐を検査できないため、判断は run に置きます。
func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], "", pipedInput(os.Stdin)); err != nil {
		log.Fatalf("%v", err)
	}
}

// pipedInput は、f が端末なら空の入力を返します。手で呼んだときに入力待ちで止まらないためです。
func pipedInput(f *os.File) io.Reader {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice != 0 {
		return strings.NewReader("")
	}

	return f
}

// run は、dir のリポジトリ（空なら今いる場所）から push する commit が足した行を集め、検査のコマンドに
// 渡します。
func run(args []string, dir string, stdin io.Reader) error {
	fs := flag.NewFlagSet("push-additions", flag.ContinueOnError)
	remote := fs.String("remote", "origin", "push 先の remote の名前")

	if err := fs.Parse(args); err != nil {
		// ヘルプ要求は失敗ではないので 0 で終える。usage は flag が既に出力している。
		if xerrors.Is(err, flag.ErrHelp) {
			return nil
		}

		return xerrors.Wrap(err, "failed to parse flags")
	}

	if fs.NArg() == 0 {
		return errNoCommand
	}

	tips, err := pushedTips(stdin)
	if err != nil {
		return err
	}

	if len(tips) == 0 {
		log.Print("push する commit はありません（参照の削除だけ）。")

		return nil
	}

	ctx := context.Background()

	var archive bytes.Buffer

	w, err := archiveAdditions(ctx, &archive, dir, *remote, tips)
	if err != nil {
		return err
	}

	log.Printf("push する commit %d 件が足した行を検査します（%d ファイル）。", w.commits, w.files)

	if w.files == 0 {
		return nil
	}

	return scan(ctx, fs.Args(), &archive)
}

// scan は、検査のコマンドに archive を渡して走らせます。
func scan(ctx context.Context, command []string, archive io.Reader) error {
	cmd := exec.CommandContext(ctx, command[0], command[1:]...) //nolint:gosec // make のレシピが渡すコマンドだけを走らせる
	cmd.Stdin = archive
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return xerrors.Wrap(errScan, err.Error())
	}

	return nil
}

// pushedTips は、git が pre-push に渡す行から、push する commit を取り出します。参照の削除は
// 数えません。行が 1 つも無ければ、手で呼ばれたものとして HEAD を返します。
func pushedTips(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read the pre-push input")
	}

	input := strings.TrimSpace(string(data))
	if input == "" {
		return []string{"HEAD"}, nil
	}

	var tips []string

	for line := range strings.SplitSeq(input, "\n") {
		fields := strings.Fields(line)
		if len(fields) != pushRefFields || !objectID.MatchString(fields[1]) {
			return nil, xerrors.Wrap(errMalformedRef, line)
		}

		if strings.Trim(fields[1], "0") != "" {
			tips = append(tips, fields[1])
		}
	}

	return tips, nil
}

// archiveAdditions は、tips から辿れて remote にまだ無い commit の足した行を、tar にして out へ
// 書きます。remote はあるのにその参照が手元に 1 つも無ければ、履歴のすべてが対象になります。
func archiveAdditions(ctx context.Context, out io.Writer, dir, remote string, tips []string) (*additionWriter, error) {
	lookup := exec.CommandContext(ctx, "git", "remote", "get-url", "--", remote) //nolint:gosec // シェルを通さず、-- の後ろに置くのでオプションとしては読まれない
	lookup.Dir = dir

	if err := lookup.Run(); err != nil {
		return nil, xerrors.Wrap(errNoRemote, remote)
	}

	w := &additionWriter{archive: tar.NewWriter(out)}

	for _, merges := range mergeArgs() {
		args := append(logArgs(), merges...)
		args = append(args, tips...)
		args = append(args, "--not", "--remotes="+remote)

		if err := w.readLog(ctx, dir, args); err != nil {
			return nil, err
		}
	}

	if err := w.archive.Close(); err != nil {
		return nil, xerrors.Wrap(err, "failed to close the archive")
	}

	return w, nil
}

// logArgs は、利用者の git の設定に左右されない形で差分を出す引数を返します。
//
// --text は、属性で差分を隠したファイルも見るためです。
func logArgs() []string {
	return []string{
		"-c", "core.quotePath=false", "log",
		"--format=" + commitPrefix + "%H", "--no-show-signature",
		"--patch", "--unified=0", "--no-renames", "--text", "--submodule=short",
		"--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/",
	}
}

// mergeArgs は、commit を親の数で 2 つに分け、それぞれの merge の差分の出し方を返します。
//
// 親が 2 つまでなら remerge で出し、衝突を解いたときなど merge で書いた行だけを見ます。取り込んだ側の
// commit は、remote に無ければそれ自身が対象になります。親が 3 つ以上の merge では、git が remerge を
// 警告だけで飛ばして成功するので、1 つ目の親との差分を出します。
func mergeArgs() [][]string {
	return [][]string{
		{"--max-parents=2", "--diff-merges=remerge"},
		{"--min-parents=3", "--diff-merges=first-parent"},
	}
}

// readLog は、git を args で走らせ、その出力の足された行を書きます。
func (w *additionWriter) readLog(ctx context.Context, dir string, args []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // シェルを通さず、commit は 16 進だけに限っている
	cmd.Dir = dir
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return xerrors.Wrap(err, "failed to open the git log output")
	}

	if err := cmd.Start(); err != nil {
		return xerrors.Wrap(err, "failed to start git log")
	}

	if err := w.consume(stdout); err != nil {
		cancel()

		_ = cmd.Wait()

		return err
	}

	if err := cmd.Wait(); err != nil {
		return xerrors.Wrap(errGitLog, strings.TrimSpace(stderr.String()))
	}

	return nil
}

// consume は、git log の出力を最後まで読みます。
func (w *additionWriter) consume(r io.Reader) error {
	reader := bufio.NewReader(r)

	for {
		raw, err := reader.ReadBytes('\n')
		if len(raw) > 0 {
			if lineErr := w.next(bytes.TrimSuffix(raw, []byte("\n"))); lineErr != nil {
				return lineErr
			}
		}

		if xerrors.Is(err, io.EOF) {
			return w.flush()
		}

		if err != nil {
			return xerrors.Wrap(err, "failed to read the git log output")
		}
	}
}

// next は、出力の 1 行を、塊の中か見出しかに応じて処理します。
func (w *additionWriter) next(line []byte) error {
	if w.oldLeft > 0 || w.newLeft > 0 {
		return w.hunkLine(line)
	}

	text := string(line)

	switch {
	case strings.HasPrefix(text, commitPrefix):
		if err := w.flush(); err != nil {
			return err
		}

		w.commits++
		w.commit = strings.TrimPrefix(text, commitPrefix)
	case strings.HasPrefix(text, "diff --git "):
		return w.flush()
	case strings.HasPrefix(text, "+++ "):
		return w.openFile(strings.TrimPrefix(text, "+++ "))
	case strings.HasPrefix(text, "@@"):
		return w.openHunk(text)
	}

	return nil
}

// openFile は、差分の新しい側のパスを読みます。削除されたファイルなら空にします。
func (w *additionWriter) openFile(name string) error {
	// 空白を含むパスの後ろには、git がタブを付ける。
	name = strings.TrimSuffix(name, "\t")

	if strings.HasPrefix(name, `"`) {
		unquoted, err := strconv.Unquote(name)
		if err != nil {
			return xerrors.Wrap(errPatch, name)
		}

		name = unquoted
	}

	w.line = 1

	if name == "/dev/null" {
		w.path = ""

		return nil
	}

	trimmed, found := strings.CutPrefix(name, "b/")
	if !found {
		return xerrors.Wrap(errPatch, name)
	}

	w.path = trimmed

	return nil
}

// openHunk は、塊の見出しを読み、行番号が元のファイルと合うところまで空行で埋めます。
func (w *additionWriter) openHunk(header string) error {
	m := hunkHeader.FindStringSubmatch(header)
	if m == nil {
		return xerrors.Wrap(errPatch, header)
	}

	oldCount, oldErr := hunkCount(m[1])
	start, startErr := strconv.Atoi(m[2])
	newCount, newErr := hunkCount(m[3])

	if err := xerrors.Join(oldErr, startErr, newErr); err != nil {
		return xerrors.Wrap(errPatch, header)
	}

	if newCount > 0 && w.path == "" {
		return xerrors.Wrap(errPatch, header)
	}

	w.oldLeft, w.newLeft = oldCount, newCount

	for newCount > 0 && w.line < start {
		w.body.WriteByte('\n')
		w.line++
	}

	return nil
}

// hunkCount は、塊の見出しの行数を読みます。省かれていれば 1 行です。
func hunkCount(s string) (int, error) {
	if s == "" {
		return 1, nil
	}

	return strconv.Atoi(s)
}

// hunkLine は、塊の中の 1 行を読み、足された行だけを残します。
func (w *additionWriter) hunkLine(line []byte) error {
	switch {
	case bytes.HasPrefix(line, []byte("+")):
		w.body.Write(line[1:])
		w.body.WriteByte('\n')
		w.line++
		w.newLeft--
	case bytes.HasPrefix(line, []byte("-")):
		w.oldLeft--
	case bytes.HasPrefix(line, []byte(`\`)):
		// 「ファイルの末尾に改行が無い」という注記。行数には数えない。
	default:
		return xerrors.Wrap(errPatch, fmt.Sprintf("commit %s, %s", w.commit, w.path))
	}

	return nil
}

// flush は、読み終えたファイルの足された行を tar へ書きます。
func (w *additionWriter) flush() error {
	name := w.commit + ":" + w.path

	if w.oldLeft > 0 || w.newLeft > 0 {
		return xerrors.Wrap(errPatch, "truncated hunk in "+name)
	}

	body := bytes.Clone(w.body.Bytes())

	w.path = ""
	w.body.Reset()

	if len(body) == 0 {
		return nil
	}

	header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: fileMode, Size: int64(len(body))}
	if err := w.archive.WriteHeader(header); err != nil {
		return xerrors.Wrap(err, "failed to archive "+name)
	}

	if _, err := w.archive.Write(body); err != nil {
		return xerrors.Wrap(err, "failed to archive "+name)
	}

	w.files++

	return nil
}
