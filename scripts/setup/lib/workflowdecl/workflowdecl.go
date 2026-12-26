// Package workflowdecl は、消す workflow の宣言を、宣言の正本から落とす。
package workflowdecl

import (
	"bytes"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/space"
)

const (
	workflowDir = ".github/workflows"
	egressFile  = ".github/egress.toml"
	checksFile  = ".github/settings/checks.json"

	unreadableChecks = "検査の宣言を読めません"
)

var (
	errNotObject = xerrors.New("検査の宣言が JSON のオブジェクトではありません")
	errNoChecks  = xerrors.New("検査の宣言に checks がありません")
	errTrailing  = xerrors.New("検査の宣言の後ろに余分な値があります")
)

var section = regexp.MustCompile(`^\[job\."([^":]+):[^"]+"\]$`)

type span struct {
	start int
	end   int
}

// Drop は、removed のうち workflow に当たるものの宣言を root の正本から落とし、変わったファイルを返す。
// どちらかの正本を書き換えられないときは、もう一方も書かない。dryRun では書き込みだけを飛ばす。
func Drop(root string, removed []string, dryRun bool) ([]string, error) {
	workflows := workflowNames(removed)

	changed, err := update(root, workflows, true)
	if err != nil || dryRun {
		return changed, err
	}

	return update(root, workflows, false)
}

func update(root string, workflows []string, dryRun bool) ([]string, error) {
	var changed []string

	for _, source := range []struct {
		file   string
		remove func(content string, workflows []string) (string, error)
	}{
		{file: egressFile, remove: func(content string, workflows []string) (string, error) {
			return removeJobs(content, workflows), nil
		}},
		{file: checksFile, remove: removeChecks},
	} {
		updated, err := files.Update(root, source.file, func(content string) (string, error) {
			return source.remove(content, workflows)
		}, dryRun)
		if err != nil {
			return nil, err
		}

		if updated {
			changed = append(changed, source.file)
		}
	}

	return changed, nil
}

func workflowNames(removed []string) []string {
	var names []string

	for _, name := range removed {
		if path.Dir(name) == workflowDir {
			names = append(names, path.Base(name))
		}
	}

	return names
}

// removeJobs は、workflows のジョブの節を本文ごと落とす。節の最後の値より後ろにある行頭のコメントは、
// 次の節を囲む撤去の印のことがあるので残す。
func removeJobs(content string, workflows []string) string {
	var kept, trailing []string

	dropping := false

	for line := range strings.SplitSeq(content, "\n") {
		if strings.HasPrefix(line, "[") {
			kept = append(kept, trailing...)
			trailing = nil
			matched := section.FindStringSubmatch(space.Trim(line))
			dropping = matched != nil && slices.Contains(workflows, matched[1])
		}

		switch {
		case !dropping:
			kept = append(kept, line)
		case strings.HasPrefix(line, "#") || (line == "" && len(trailing) > 0):
			trailing = append(trailing, line)
		default:
			trailing = nil
		}
	}

	return strings.Join(append(kept, trailing...), "\n")
}

// removeChecks は、workflows の検査を落とす。該当が無ければ、整形も含めて content をそのまま返す。
func removeChecks(content string, workflows []string) (string, error) {
	at, err := checksRange(content)
	if err != nil {
		return "", err
	}

	var checks []json.RawMessage
	if err := json.Unmarshal([]byte(content[at.start:at.end]), &checks); err != nil {
		return "", xerrors.Wrap(err, "checks が配列ではありません")
	}

	if checks == nil {
		return "", errNoChecks
	}

	kept := make([]string, 0, len(checks))

	for _, check := range checks {
		var declared struct {
			Workflow string `json:"workflow"`
		}
		if err := json.Unmarshal(check, &declared); err != nil {
			return "", xerrors.Wrap(err, unreadableChecks)
		}

		if !slices.Contains(workflows, declared.Workflow) {
			kept = append(kept, string(check))
		}
	}

	if len(kept) == len(checks) {
		return content, nil
	}

	var formatted bytes.Buffer

	rebuilt := content[:at.start] + "[" + strings.Join(kept, ",") + "]" + content[at.end:]
	if err := json.Indent(&formatted, []byte(space.Trim(rebuilt)), "", "  "); err != nil {
		return "", xerrors.Wrap(err, "検査の宣言を整形できません")
	}

	return formatted.String() + "\n", nil
}

// checksRange は、最上位の checks の値が content のどこに在るかを返す。値の範囲だけを差し替えれば、
// ほかのキーと並びは元のまま残る。
func checksRange(content string) (span, error) {
	decoder := json.NewDecoder(strings.NewReader(content))

	opening, err := decoder.Token()
	if err != nil {
		return span{}, xerrors.Wrap(err, unreadableChecks)
	}

	if opening != json.Delim('{') {
		return span{}, errNotObject
	}

	var (
		at    span
		found bool
	)

	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return span{}, xerrors.Wrap(err, unreadableChecks)
		}

		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return span{}, xerrors.Wrap(err, unreadableChecks)
		}

		if key == "checks" {
			found = true
			at.end = int(decoder.InputOffset())
			at.start = at.end - len(value)
		}
	}

	if _, err := decoder.Token(); err != nil {
		return span{}, xerrors.Wrap(err, unreadableChecks)
	}

	if _, err := decoder.Token(); !xerrors.Is(err, io.EOF) {
		return span{}, errTrailing
	}

	if !found {
		return span{}, errNoChecks
	}

	return at, nil
}
