package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// hookCommand は、.lefthook.yaml の項目 1 つ。
type hookCommand struct {
	Files    string `yaml:"files"`
	Run      string `yaml:"run"`
	UseStdin bool   `yaml:"use_stdin"`
}

// prePush は、.lefthook.yaml の pre-push から name の項目を返す。
func prePush(t *testing.T, name string) hookCommand {
	t.Helper()

	content, err := os.ReadFile("../../../.lefthook.yaml")
	require.NoError(t, err)

	var hooks map[string]struct {
		Commands map[string]hookCommand `yaml:"commands"`
	}

	require.NoError(t, yaml.Unmarshal(content, &hooks))
	require.Contains(t, hooks["pre-push"].Commands, name)

	return hooks["pre-push"].Commands[name]
}

func TestPrePushSecretScan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("secret-scan は、正味の差分が無い push でも飛ばされない形で定義されている", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan")
			assert.Equal(t, "echo .lefthook.yaml", command.Files)
			assert.Contains(t, command.Run, "{files}")
		})

		t.Run("secret-scan-push は、正味の差分が無い push でも飛ばされない形で定義されている", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan-push")
			assert.Equal(t, "echo .lefthook.yaml", command.Files)
			assert.Contains(t, command.Run, "{files}")
		})

		t.Run("secret-scan-push は、push する参照の一覧を標準入力で、remote の名前を引用して受け取る", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan-push")
			assert.True(t, command.UseStdin)
			assert.Contains(t, command.Run, "REMOTE='{1}'")
		})
	})
}
