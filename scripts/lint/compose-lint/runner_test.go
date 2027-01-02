package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	runnerImage = "localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から}"
	goRunner    = "services:\n  go_runner:\n    image: " + runnerImage + "\n    pull_policy: never\n    build: !reset null\n"
)

func runnerServices() map[string]service {
	return map[string]service{
		"go_runner": {Build: build{Context: ".", Dockerfile: runnerDockerfile, Target: "go_tools"}},
		"api":       {Build: build{Context: ".", Dockerfile: "docker/server/Dockerfile", Target: "tooling"}},
	}
}

func parseOverride(t *testing.T, body string) runnersOverride {
	t.Helper()

	got, err := loadOverride(writeFile(t, "compose.yaml", body))
	require.NoError(t, err)

	return got
}

func declare(t *testing.T, body string) map[string]yaml.Node {
	t.Helper()

	var declared map[string]yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(body), &declared))

	return declared
}

func Test_loadOverride(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("知らないキーも落とさずに読み出す", func(t *testing.T) {
			t.Parallel()

			got, err := loadOverride(writeFile(t, "compose.yaml", goRunner+"extra: 1\n"))

			require.NoError(t, err)
			assert.Contains(t, got.Others, "extra")
			assert.Equal(t, runnerImage, got.Services["go_runner"]["image"].Value)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ファイルが無ければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadOverride(filepath.Join(t.TempDir(), "absent.yaml"))

			require.ErrorIs(t, err, os.ErrNotExist)
		})

		t.Run("YAML として読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadOverride(writeFile(t, "compose.yaml", "services: [\n"))

			require.ErrorContains(t, err, "failed to parse")
		})

		t.Run("文書が 2 つ在れば失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadOverride(writeFile(t, "compose.yaml", goRunner+"---\nservices: {}\n"))

			require.ErrorIs(t, err, errDocuments)
		})
	})
}

func Test_checkRunners(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("規則に合えば問題なしとする", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRunners([]string{"go_runner"}, runnerServices(), parseOverride(t, goRunner)))
		})

		t.Run("override に宣言の無いツールランナーを報告する", func(t *testing.T) {
			t.Parallel()

			got := checkRunners([]string{"go_runner"}, runnerServices(), parseOverride(t, "services: {}\n"))

			assert.Contains(t, got, "go_runner: image は")
		})

		t.Run("compose に宣言の無いツールランナーを報告する", func(t *testing.T) {
			t.Parallel()

			got := checkRunners([]string{"go_runner"}, nil, parseOverride(t, goRunner))

			assert.Contains(t, got, "go_runner: build は")
		})

		t.Run("一覧に無い service の override を報告する", func(t *testing.T) {
			t.Parallel()

			got := checkRunners([]string{"go_runner"}, runnerServices(), parseOverride(t, goRunner+"  api:\n    image: postgres:18\n"))

			assert.Contains(t, got, "api: override に在りますが")
			assert.NotContains(t, got, "go_runner: ")
		})

		t.Run("一覧に無いのに同じ Dockerfile から組む service を報告する", func(t *testing.T) {
			t.Parallel()

			services := runnerServices()
			services["extra"] = services["go_runner"]

			got := checkRunners([]string{"go_runner"}, services, parseOverride(t, goRunner))

			assert.Contains(t, got, "extra: "+runnerDockerfile)
		})

		t.Run("services のほかのキーを報告する", func(t *testing.T) {
			t.Parallel()

			got := checkRunners([]string{"go_runner"}, runnerServices(), parseOverride(t, goRunner+"volumes: {}\n"))

			assert.Contains(t, got, "volumes: ")
		})
	})
}

func Test_checkBuild(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた形なら空を返す", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Others = declare(t, "secrets: [github_token]\n")

			assert.Empty(t, checkBuild(declared))
		})

		t.Run("イメージの名前を決めていれば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Image = "x"

			assert.Contains(t, checkBuild(declared), "image と extends")
		})

		t.Run("ほかの宣言を継げば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Extends = declare(t, "extends: {service: base}\n")["extends"]

			assert.Contains(t, checkBuild(declared), "image と extends")
		})

		t.Run("別のディレクトリから組めば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Context = "./docker"

			assert.Contains(t, checkBuild(declared), "context")
		})

		t.Run("別の Dockerfile から組めば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkBuild(runnerServices()["api"]), "dockerfile")
		})

		t.Run("段を変数で選べば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Target = "${TARGET:-go_tools}"

			assert.Contains(t, checkBuild(declared), "target")
		})

		t.Run("認証のほかの secret を渡せば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Others = declare(t, "secrets: [github_token, tool_config]\n")

			assert.Contains(t, checkBuild(declared), "secrets は")
		})

		t.Run("secret の並びを別名で書けば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Others = map[string]yaml.Node{"secrets": declare(t, "x: &s [tool_config]\nsecrets: *s\n")["secrets"]}

			assert.Contains(t, checkBuild(declared), "secrets は")
		})

		t.Run("別の secret に認証の名前を付けて渡せば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Others = declare(t, "secrets: [{source: tool_config, target: github_token}]\n")

			assert.Contains(t, checkBuild(declared), "secrets は")
		})

		t.Run("ほかの入力を足せば報告する", func(t *testing.T) {
			t.Parallel()

			declared := runnerServices()["go_runner"]
			declared.Build.Others = map[string]yaml.Node{"additional_contexts": {}}

			assert.Contains(t, checkBuild(declared), "additional_contexts")
		})
	})
}

func Test_isOtherSecret(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認証の secret だけを、ほかの物と数えない", func(t *testing.T) {
			t.Parallel()

			declared := declare(t, "token: github_token\nother: tool_config\n")
			token, other := declared["token"], declared["other"]

			assert.False(t, isOtherSecret(&token))
			assert.True(t, isOtherSecret(&other))
		})
	})
}

func Test_checkRunner(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("決めた形なら空を返す", func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, checkRunner("go_tools", declare(t, "image: "+runnerImage+"\npull_policy: never\nbuild: !reset null\n")))
		})

		t.Run("上流のイメージを名指せば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner("go_tools", declare(t, "image: golang:${TOOL_IMAGE_TAG:?make から}"+"\npull_policy: never\nbuild: !reset null\n")),
				"image は",
			)
		})

		t.Run("別の段の名前なら報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner("node_tools", declare(t, "image: "+runnerImage+"\npull_policy: never\nbuild: !reset null\n")),
				"node_tools",
			)
		})

		t.Run("タグが無くても起動できる形なら報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner(
					"go_tools",
					declare(t, "image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:-latest}"+"\npull_policy: never\nbuild: !reset null\n"),
				),
				"image は",
			)
		})

		t.Run("タグの後ろに別の式が続けば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner("go_tools", declare(t, "image: "+runnerImage+"${EXTRA:-x}"+"\npull_policy: never\nbuild: !reset null\n")),
				"image は",
			)
		})

		t.Run("タグの式が閉じていなければ報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner(
					"go_tools",
					declare(t, "image: localhost/gobp-tools/go_tools:${TOOL_IMAGE_TAG:?make から"+"\npull_policy: never\nbuild: !reset null\n"),
				),
				"image は",
			)
		})

		t.Run("pull_policy が無ければ報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("go_tools", declare(t, "image: "+runnerImage+"\nbuild: !reset null\n")), "pull_policy は")
		})

		t.Run("無いときに registry から取る設定なら報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner("go_tools", declare(t, "image: "+runnerImage+"\npull_policy: missing\nbuild: !reset null\n")),
				"pull_policy は",
			)
		})

		t.Run("pull_policy の値を捨てる指定なら報告する", func(t *testing.T) {
			t.Parallel()

			declared := declare(t, "image: "+runnerImage+"\npull_policy: !reset never\nbuild: !reset null\n")

			assert.Contains(t, checkRunner("go_tools", declared), "pull_policy は")
		})

		t.Run("build を外していなければ報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("go_tools", declare(t, "image: "+runnerImage+"\npull_policy: never\n")), "build は")
		})

		t.Run("build を外さずに値だけを空にすれば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, checkRunner("go_tools", declare(t, "image: "+runnerImage+"\npull_policy: never\nbuild: null\n")), "build は")
		})

		t.Run("ほかの指定が在れば報告する", func(t *testing.T) {
			t.Parallel()

			assert.Contains(
				t,
				checkRunner("go_tools", declare(t, "image: "+runnerImage+"\npull_policy: never\nbuild: !reset null\n"+"user: root\n")),
				"ほかは書けません",
			)
		})
	})
}

func Test_plainText(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("文字列だけを返す", func(t *testing.T) {
			t.Parallel()

			declared := declare(t, "text: a\nreset: !reset a\n")

			assert.Equal(t, "a", plainText(declared["text"]))
			assert.Empty(t, plainText(declared["reset"]))
			assert.Empty(t, plainText(declared["absent"]))
		})

		t.Run("別名は、付けた名前を値と取り違えない", func(t *testing.T) {
			t.Parallel()

			declared := declare(t, "other: &github_token tool_config\nalias: *github_token\n")

			assert.Equal(t, "tool_config", plainText(declared["other"]))
			assert.Empty(t, plainText(declared["alias"]))
		})
	})
}
