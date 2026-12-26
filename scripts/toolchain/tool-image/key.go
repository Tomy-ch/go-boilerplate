package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	dockerfilePath = "docker/tools/Dockerfile"
	composePath    = "docker-compose.yaml"
	overridePath   = "docker/tools/compose.yaml"
	ignorePath     = ".dockerignore"

	// BuildKit は、これが在ると ignorePath を読まない。
	ownIgnorePath = dockerfilePath + ".dockerignore"
)

var (
	errNotRegular = xerrors.New("通常のファイルではありません")
	errOwnIgnore  = xerrors.New(ownIgnorePath + " は使えません。" + ignorePath + " に書いてください")
)

// imageKey は、ツールランナーのイメージの中身を決める入力から、イメージのタグを作ります。
// platform は、DOCKER_DEFAULT_PLATFORM の値です。
func imageKey(root, platform string) (string, error) {
	if _, err := os.Lstat(filepath.Join(root, ownIgnorePath)); !xerrors.Is(err, os.ErrNotExist) {
		return "", xerrors.Join(errOwnIgnore, err)
	}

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
		content, mode, err := readInput(root, name)
		if err != nil {
			return "", err
		}

		writeField(sum, fmt.Sprintf("%s mode=%o", name, mode), content)
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// readInput は、入力のファイルの中身と、COPY が写す権限を返します。途中のディレクトリも含めて、リンクはたどりません。
func readInput(root, name string) ([]byte, fs.FileMode, error) {
	path := root

	var info fs.FileInfo

	for part := range strings.SplitSeq(name, "/") {
		if info != nil && !info.IsDir() {
			return nil, 0, xerrors.Wrap(errNotRegular, name)
		}

		path = filepath.Join(path, part)

		var err error
		if info, err = os.Lstat(path); err != nil {
			return nil, 0, xerrors.Wrap(err, "イメージの入力を読めません")
		}
	}

	if !info.Mode().IsRegular() {
		return nil, 0, xerrors.Wrap(errNotRegular, name)
	}

	content, err := fs.ReadFile(os.DirFS(root), name)
	if err != nil {
		return nil, 0, xerrors.Wrap(err, "イメージの入力を読めません")
	}

	return content, info.Mode().Perm(), nil
}

// writeField は、隣の値と混ざらないように長さを付けて書きます。hash.Hash の Write は失敗しません。
func writeField(sum io.Writer, name string, content []byte) {
	_, _ = fmt.Fprintf(sum, "%d %s %d ", len(name), name, len(content))
	_, _ = sum.Write(content)
}
