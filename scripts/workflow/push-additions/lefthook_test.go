package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	yamlString = "!!str"
	yamlBool   = "!!bool"
)

// hookCommand は、.lefthook.yaml の項目 1 つ。
type hookCommand map[string]yaml.Node

// value は、key の値を返す。lefthook が違う型として読む書き方は通さない。
func (c hookCommand) value(t *testing.T, key, tag string) string {
	t.Helper()

	node, ok := c[key]
	require.True(t, ok, key)
	require.Equal(t, tag, node.ShortTag(), key)

	return node.Value
}

// prePush は、全部の項目が run を持つことを確かめて、.lefthook.yaml の pre-push から name の項目を返す。
func prePush(t *testing.T, name string) hookCommand {
	t.Helper()

	content, err := os.ReadFile("../../../.lefthook.yaml")
	require.NoError(t, err)

	var hooks map[string]yaml.Node

	require.NoError(t, yaml.Unmarshal(content, &hooks))

	var hook struct {
		Commands map[string]hookCommand
	}

	node := hooks["pre-push"]
	require.NoError(t, node.Decode(&hook))

	for _, command := range hook.Commands {
		command.value(t, "run", yamlString)
	}

	require.Contains(t, hook.Commands, name)

	return hook.Commands[name]
}

func TestPrePushSecretScan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("secret-scan は、正味の差分が無い push でも飛ばされない形で定義されている", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan")
			assert.Equal(t, "echo .lefthook.yaml", command.value(t, "files", yamlString))
			assert.Contains(t, command.value(t, "run", yamlString), "{files}")
		})

		t.Run("secret-scan-push は、正味の差分が無い push でも飛ばされない形で定義されている", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan-push")
			assert.Equal(t, "echo .lefthook.yaml", command.value(t, "files", yamlString))
			assert.Contains(t, command.value(t, "run", yamlString), "{files}")
		})

		t.Run("secret-scan-push は、push する参照の一覧を標準入力で、remote の名前を引用して受け取る", func(t *testing.T) {
			t.Parallel()

			command := prePush(t, "secret-scan-push")
			assert.Equal(t, "true", command.value(t, "use_stdin", yamlBool))
			assert.Contains(t, command.value(t, "run", yamlString), "REMOTE='{1}'")
		})
	})
}
