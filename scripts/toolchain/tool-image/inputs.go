package main

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

var (
	errUnsupported = xerrors.New("イメージの入力を読み取れない書き方です")
	errNoInput     = xerrors.New("COPY が 1 つも見つかりません")

	parserDirective = regexp.MustCompile(`(?i)^#\s*(syntax|escape)\s*=`)
	plainPath       = regexp.MustCompile(`^[\w@+][\w@+./-]*$`)
)

// instruction は、Dockerfile の 1 つの命令です。continued は、2 行以上にわたることを表します。
type instruction struct {
	name      string
	args      []string
	continued bool
}

// copiedFiles は、Dockerfile の COPY が作業ツリーから取り込むファイルを、重複なしの名前順で返します。
// 読み取れない書き方が在れば、入力の漏れを防ぐために失敗します。
func copiedFiles(dockerfile string) ([]string, error) {
	instructions, err := parse(dockerfile)
	if err != nil {
		return nil, err
	}

	stages := map[string]bool{}

	var files []string

	for _, in := range instructions {
		switch in.name {
		case "FROM":
			if stage, ok := stageName(in.args); ok {
				stages[stage] = true
			}
		case "COPY":
			sources, err := copySources(in, stages)
			if err != nil {
				return nil, err
			}

			files = append(files, sources...)
		case "ADD", "ONBUILD":
			return nil, unsupported(in)
		case "RUN":
			if !readsNoContext(in.args) {
				return nil, unsupported(in)
			}
		}
	}

	if len(files) == 0 {
		return nil, errNoInput
	}

	slices.Sort(files)

	return slices.Compact(files), nil
}

// parse は、Dockerfile を命令に分けます。コメントと空の行は除きます。
func parse(dockerfile string) ([]instruction, error) {
	var (
		instructions []instruction
		pending      []string
		lines        int
	)

	for line := range strings.Lines(dockerfile) {
		line = strings.TrimSpace(line)

		if parserDirective.MatchString(line) {
			return nil, xerrors.Wrap(errUnsupported, line)
		}

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		body, continues := strings.CutSuffix(line, `\`)
		pending = append(pending, strings.Fields(body)...)
		lines++

		if continues {
			continue
		}

		if len(pending) > 0 {
			instructions = append(instructions, instruction{
				name:      strings.ToUpper(pending[0]),
				args:      pending[1:],
				continued: lines > 1,
			})
		}

		pending, lines = nil, 0
	}

	if len(pending) > 0 {
		return nil, xerrors.Wrap(errUnsupported, "行の継続で終わっています: "+strings.Join(pending, " "))
	}

	return instructions, nil
}

// stageName は、FROM の引数から段の名前を返します。
func stageName(args []string) (string, bool) {
	for i, arg := range args {
		if strings.EqualFold(arg, "AS") && i+1 < len(args) {
			return strings.ToLower(args[i+1]), true
		}
	}

	return "", false
}

// copySources は、COPY が作業ツリーから取り込むパスを返します。先に宣言した段からの COPY は、取り込むものが無いとします。
func copySources(in instruction, stages map[string]bool) ([]string, error) {
	const minArgs = 2

	if in.continued || len(in.args) < minArgs {
		return nil, unsupported(in)
	}

	if from, ok := strings.CutPrefix(in.args[0], "--from="); ok {
		if !stages[strings.ToLower(from)] {
			return nil, unsupported(in)
		}

		return nil, nil
	}

	sources := in.args[:len(in.args)-1]
	for _, source := range sources {
		if !plainPath.MatchString(source) || !filepath.IsLocal(source) || filepath.Clean(source) != source {
			return nil, unsupported(in)
		}
	}

	return sources, nil
}

// readsNoContext は、RUN が作業ツリーのファイルを読まないことを確かめます。
func readsNoContext(args []string) bool {
	for _, arg := range args {
		if strings.Contains(arg, "<<") {
			return false
		}

		mount, ok := strings.CutPrefix(arg, "--mount=")
		if ok && !slices.Contains(strings.Split(mount, ","), "type=secret") {
			return false
		}
	}

	return true
}

func unsupported(in instruction) error {
	return xerrors.Wrap(errUnsupported, in.name+" "+strings.Join(in.args, " "))
}
