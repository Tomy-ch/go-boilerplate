package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"go-boilerplate/pkg/xerrors"
)

const (
	dockerfilePath = "docker/tools/Dockerfile"
	composePath    = "docker-compose.yaml"
	overridePath   = "docker/tools/compose.yaml"
	ignorePath     = ".dockerignore"

	executableBits = 0o111
)

var errNotRegular = xerrors.New("通常のファイルではありません")

// imageKey は、ツールランナーのイメージの中身を決める入力から、イメージのタグを作ります。
// platform は、DOCKER_DEFAULT_PLATFORM の値です。
func imageKey(root, platform string) (string, error) {
	dockerfile, _, err := readInput(root, dockerfilePath)
	if err != nil {
		return "", err
	}

	files, err := copiedFiles(string(dockerfile))
	if err != nil {
		return "", xerrors.Wrap(err, dockerfilePath)
	}

	sum := sha256.New()
	writeField(sum, "platform", []byte(platform))

	for _, name := range slices.Concat([]string{dockerfilePath, composePath, overridePath, ignorePath}, files) {
		content, executable, err := readInput(root, name)
		if err != nil {
			return "", err
		}

		writeField(sum, fmt.Sprintf("%s executable=%t", name, executable), content)
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// readInput は、入力のファイルの中身と、実行できるかを返します。
func readInput(root, name string) ([]byte, bool, error) {
	path := filepath.Join(root, filepath.FromSlash(name))

	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, xerrors.Wrap(err, "イメージの入力を読めません")
	}

	if !info.Mode().IsRegular() {
		return nil, false, xerrors.Wrap(errNotRegular, name)
	}

	content, err := os.ReadFile(path) //nolint:gosec // Dockerfile が名指す、リポジトリの中のパス
	if err != nil {
		return nil, false, xerrors.Wrap(err, "イメージの入力を読めません")
	}

	return content, info.Mode()&executableBits != 0, nil
}

// writeField は、隣の値と混ざらないように長さを付けて書きます。hash.Hash の Write は失敗しません。
func writeField(sum io.Writer, name string, content []byte) {
	_, _ = fmt.Fprintf(sum, "%d %s %d ", len(name), name, len(content))
	_, _ = sum.Write(content)
}
