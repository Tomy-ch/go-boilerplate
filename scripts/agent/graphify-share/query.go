package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const queryBudget = "8000"

var (
	errQueryUsage   = xerrors.New(`使い方: make graphify-query Q="<問い>" [GRAPH=<graph.json のパス>]`)
	errQueryNoGraph = xerrors.New("グラフがありません。`make graphify-fetch` で共有グラフを取得するか、`make graphify-update` で生成してください")
	errQueryFailed  = xerrors.New("graphify query が 0 以外で終わりました。該当なし・曖昧・失敗のどれかは出力を確認してください")
)

type graphAsker func(out, notes io.Writer, args ...string) error

func queryGraph(env func(string) string, run commandRunner, ask graphAsker, out, notes io.Writer) error {
	question := env("Q")
	if strings.TrimSpace(question) == "" {
		return errQueryUsage
	}
	graph, err := selectGraph(env("GRAPH"))
	if err != nil {
		return err
	}
	if _, err := graphifyVersion(run, lockFilename); err != nil {
		return xerrors.Wrap(err, "手元の Graphify を使えません。`make graphify-install` が固定版を入れます")
	}
	commit, err := graphSource(graph)
	if err != nil {
		return err
	}
	head, freshness := graphFreshness(run, commit)
	if _, err := fmt.Fprintf(notes, "グラフ: %s / 生成元: %s / 比較先 HEAD: %s / 鮮度: %s\n", graph, commit, head, freshness); err != nil {
		return err
	}
	if err := ask(out, notes, "query", question, "--budget", queryBudget, "--graph", graph); err != nil {
		return xerrors.Wrap(errQueryFailed, err.Error())
	}
	return nil
}

func selectGraph(explicit string) (string, error) {
	candidates := []string{filepath.Join(graphOutput, graphArtifactFile), filepath.Join(consumerOutput, graphArtifactFile)}
	if explicit != "" {
		candidates = []string{explicit}
	}
	for _, candidate := range candidates {
		_, err := os.Stat(candidate)
		if err == nil {
			return candidate, nil
		}
		if !xerrors.Is(err, fs.ErrNotExist) {
			return "", xerrors.Wrap(err, "グラフを確認できません")
		}
	}
	return "", xerrors.Wrap(errQueryNoGraph, strings.Join(candidates, "、"))
}

func graphSource(graph string) (string, error) {
	data, err := readShareFile(filepath.Dir(graph), filepath.Base(graph))
	if err != nil {
		return "", xerrors.Wrap(err, "グラフを読み込めません")
	}
	var info struct {
		BuiltAtCommit string `json:"built_at_commit"` //nolint:tagliatelle // Graphify が生成する外部 JSON のキーです。
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", xerrors.Wrap(err, "グラフを JSON として読めません")
	}
	if !commitPattern.MatchString(info.BuiltAtCommit) {
		return freshnessUnknown, nil
	}
	return info.BuiltAtCommit, nil
}

func askGraphify(out, notes io.Writer, args ...string) error {
	command := exec.CommandContext(context.Background(), "graphify", args...) //nolint:gosec // 問いはシェルに渡さず、1 つの引数として渡します。
	// 既定では、query を実行するだけでホームにある版の古いスキルを書き換える。
	command.Env = append(os.Environ(), "GRAPHIFY_NO_AUTO_REFRESH=1")
	command.Stdout, command.Stderr = out, notes
	return command.Run()
}
