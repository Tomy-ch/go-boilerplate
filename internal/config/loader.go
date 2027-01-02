package config

import (
	"bytes"
	"os"

	root "go-boilerplate"
	"go-boilerplate/pkg/xerrors"

	"github.com/joho/godotenv"
)

// embeddedEnvFile は、バイナリへ埋め込む env ファイルのパスです。
const embeddedEnvFile = "env/.env"

// embeddedAppEnv は、埋め込み env ファイルの APP_ENV 値を OS env へのマージ前に捕捉したもの。
// バイナリに焼き込まれた env の素性を表し、production モードでの materialize-env 忘れ検出に用いる。
var embeddedAppEnv string

// Load は、埋め込まれた env ファイルから環境変数を設定します。
// 既に設定済みの環境変数は上書きしません（実行時注入を優先）。
func Load() error {
	b, err := root.FS.ReadFile(embeddedEnvFile)
	if err != nil {
		return xerrors.Join(ErrFailedToLoadEnvFile, err)
	}

	kv, err := parseEnvFile(b)
	if err != nil {
		return err
	}

	embeddedAppEnv = kv["APP_ENV"]

	for k, v := range kv {
		if _, ok := os.LookupEnv(k); ok {
			continue
		}
		if err := os.Setenv(k, v); err != nil {
			return xerrors.Join(ErrFailedToParseConfig, err)
		}
	}
	return nil
}

// parseEnvFile は、env ファイルの内容をキーと値へ解析します。
// 解析の元のエラーはファイルの内容を含むため、返すエラーからはたどれません。
func parseEnvFile(content []byte) (map[string]string, error) {
	kv, err := godotenv.Parse(bytes.NewReader(content))
	if err != nil {
		return nil, ErrFailedToParseEnvFile
	}
	return kv, nil
}
