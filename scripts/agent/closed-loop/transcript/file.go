package transcript

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/klauspost/compress/zstd"

	"go-boilerplate/pkg/xerrors"
)

const (
	compressedSuffix = ".zst"
	// expandedLimit は、圧縮された記録を展開する大きさの上限です。
	expandedLimit = 512 << 20
)

var (
	errNotRegular = xerrors.New("セッションの記録が、リンクを含まないパスの通常ファイルではありません")
	errTooLarge   = xerrors.New("展開したセッションの記録が大きすぎます")
)

// readFirst は、files のうち最初に存在するものを読みます。存在するのに読めなければ、次を試さずに失敗します。
func readFirst(files []string) (string, error) {
	for _, file := range files {
		content, err := readRegular(file)
		if !xerrors.Is(err, fs.ErrNotExist) {
			return content, err
		}
	}

	return "", fs.ErrNotExist
}

// readRegular は、通常のファイルの中身を返します。名前が .zst で終われば展開します。リンクはパスの途中でもたどらず、
// FIFO でも待ちません。
func readRegular(file string) (string, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_NOCTTY, 0) //nolint:gosec // 置き場の中と確かめたパス
	if err != nil {
		return "", err
	}

	defer func() { _ = f.Close() }()

	if err := verify(f, file); err != nil {
		return "", err
	}

	if filepath.Ext(file) == compressedSuffix {
		return expand(f, expandedLimit)
	}

	content, err := io.ReadAll(f)

	return string(content), err
}

// verify は、開いた f が、いま file にある通常のファイルそのものかを確かめます。
func verify(f *os.File, file string) error {
	opened, err := f.Stat()
	if err != nil {
		return err
	}

	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return err
	}

	named, err := os.Lstat(file)
	if err != nil {
		return err
	}

	if !opened.Mode().IsRegular() || resolved != file || !os.SameFile(opened, named) {
		return errNotRegular
	}

	return nil
}

// expand は、zstd の r を展開します。limit バイトを超えれば失敗します。
func expand(r io.Reader, limit int64) (string, error) {
	decoder, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return "", err
	}

	defer decoder.Close()

	var content bytes.Buffer

	size, err := io.Copy(&content, io.LimitReader(decoder, limit+1))
	if err != nil {
		return "", err
	}

	if size > limit {
		return "", errTooLarge
	}

	return content.String(), nil
}
