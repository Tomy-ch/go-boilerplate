// Package zstdlog は、zstd で圧縮されたセッションの記録を展開します。
package zstdlog

import (
	"bufio"
	"io"

	"github.com/klauspost/compress/zstd"

	"go-boilerplate/pkg/xerrors"
)

// Suffix は、圧縮された記録の名前の末尾です。
const Suffix = ".zst"

const expandedLimit = 512 << 20

var errTooLarge = xerrors.New("展開したセッションの記録が大きすぎます")

// Expand は、r を展開した中身を返します。展開した大きさが 512 MiB を超えれば失敗します。
func Expand(r io.Reader) (string, error) {
	return expand(r, expandedLimit)
}

func expand(r io.Reader, limit int64) (string, error) {
	compressed := bufio.NewReader(r)

	// 展開器は、1 バイトも無い入力を、空の中身として成功させる。
	switch _, err := compressed.Peek(1); {
	case xerrors.Is(err, io.EOF):
		return "", io.ErrUnexpectedEOF
	case err != nil:
		return "", err
	}

	decoder, err := zstd.NewReader(compressed, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return "", err
	}

	defer decoder.Close()

	content, err := io.ReadAll(io.LimitReader(decoder, limit+1))
	if err != nil {
		return "", err
	}

	if int64(len(content)) > limit {
		return "", errTooLarge
	}

	return string(content), nil
}
