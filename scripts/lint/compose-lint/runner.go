package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

const (
	runnerDockerfile = "docker/tools/Dockerfile"
	runnerRepository = "localhost/gobp-tools/"
	runnerTag        = ":${TOOL_IMAGE_TAG:?"
)

// errNoRunner は、ツールランナーの Dockerfile から組むサービスが compose に無いことを表す。
var errNoRunner = xerrors.New("no service is built from " + runnerDockerfile)

// loadOverride は、override の全体を、キーを取捨せずに読み出します。
func loadOverride(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // path は -runners フラグ。既定はリポジトリ内のリテラル
	if err != nil {
		return nil, xerrors.Wrap(err, "failed to read "+path)
	}

	var override map[string]any
	if err := yaml.Unmarshal(raw, &override); err != nil {
		return nil, xerrors.Wrap(err, "failed to parse "+path)
	}

	return override, nil
}

// checkRunners は、override がツールランナーのイメージの名前だけを決めているかを検査し、違反の報告文を返します
// （違反が無ければ空文字）。
//
// pin-images は override を走査しないので、上流のイメージや余分な指定が入ることをここで止めます。
func checkRunners(services map[string]service, override map[string]any) (string, error) {
	targets := map[string]string{}

	for name, svc := range services {
		if svc.Build.Dockerfile == runnerDockerfile {
			targets[name] = svc.Build.Target
		}
	}

	if len(targets) == 0 {
		return "", errNoRunner
	}

	var problems []string

	for _, key := range slices.Sorted(maps.Keys(override)) {
		if key != "services" {
			problems = append(problems, key+": services のほかは書けません")
		}
	}

	declared, _ := override["services"].(map[string]any)

	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if _, ok := targets[name]; !ok {
			problems = append(problems, name+": "+runnerDockerfile+" から組むサービスではありません")
		}
	}

	for _, name := range slices.Sorted(maps.Keys(targets)) {
		if problem := checkRunner(targets[name], declared[name]); problem != "" {
			problems = append(problems, name+": "+problem)
		}
	}

	if len(problems) == 0 {
		return "", nil
	}

	return "ツールランナーの override が規則に合いません:\n  " + strings.Join(problems, "\n  "), nil
}

// checkRunner は、1 つのツールランナーの宣言の問題を返します（問題が無ければ空文字）。
func checkRunner(target string, declared any) string {
	const keys = 2

	runner, _ := declared.(map[string]any)
	image, _ := runner["image"].(string)

	if !strings.HasPrefix(image, runnerRepository+target+runnerTag) || !strings.HasSuffix(image, "}") {
		return fmt.Sprintf("image は %s%s%s<案内>} の形で書いてください", runnerRepository, target, runnerTag)
	}

	if runner["pull_policy"] != "never" {
		return "pull_policy は never にしてください"
	}

	if len(runner) != keys {
		return "image と pull_policy のほかは書けません"
	}

	return ""
}
