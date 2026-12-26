package main

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

const (
	runnerDockerfile = "docker/tools/Dockerfile"
	runnerRepository = "localhost/gobp-tools/"
)

var (
	runnerTag   = regexp.MustCompile(`^:\$\{TOOL_IMAGE_TAG:\?[^${}]+\}$`)
	fixedTarget = regexp.MustCompile(`^\w+$`)
)

type runnersOverride struct {
	Services map[string]map[string]yaml.Node `yaml:"services"`
	Others   map[string]yaml.Node            `yaml:",inline"`
}

func loadOverride(path string) (runnersOverride, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // path は -runners フラグ。既定はリポジトリ内のリテラル
	if err != nil {
		return runnersOverride{}, xerrors.Wrap(err, "failed to read "+path)
	}

	var override runnersOverride
	if err := decodeDocument(raw, &override); err != nil {
		return runnersOverride{}, xerrors.Wrap(err, "failed to parse "+path)
	}

	return override, nil
}

// checkRunners は、違反の報告文を返します。pin-images は override を走査しないので、上流のイメージや余分な指定が入ることをここで止めます。
func checkRunners(names []string, services map[string]service, override runnersOverride) string {
	var problems []string

	for _, key := range slices.Sorted(maps.Keys(override.Others)) {
		problems = append(problems, key+": services のほかは書けません")
	}

	for _, name := range slices.Sorted(maps.Keys(override.Services)) {
		if !slices.Contains(names, name) {
			problems = append(problems, name+": override に在りますが、"+toolRunnersKey+" に在りません")
		}
	}

	for _, name := range slices.Sorted(maps.Keys(services)) {
		if services[name].Build.Dockerfile == runnerDockerfile && !slices.Contains(names, name) {
			problems = append(problems, name+": "+runnerDockerfile+" から組みますが、"+toolRunnersKey+" に在りません")
		}
	}

	for _, name := range names {
		if problem := checkBuild(services[name]); problem != "" {
			problems = append(problems, name+": "+problem)
		}

		if problem := checkRunner(services[name].Build.Target, override.Services[name]); problem != "" {
			problems = append(problems, name+": "+problem)
		}
	}

	if len(problems) == 0 {
		return ""
	}

	return "ツールランナーの宣言が規則に合いません:\n  " + strings.Join(problems, "\n  ")
}

// checkBuild は、tool-image が名前を決めるのに読む入力と、組み立ての入力がずれる宣言を拒みます。
func checkBuild(svc service) string {
	if svc.Image != "" || !svc.Extends.IsZero() {
		return "image と extends は書けません（イメージの名前と build の宣言が、ここから読めなくなります）"
	}

	declared := svc.Build
	if declared.Context != "." || declared.Dockerfile != runnerDockerfile || !fixedTarget.MatchString(declared.Target) {
		return "build は context: . と dockerfile: " + runnerDockerfile + " と固定の target で書いてください"
	}

	for _, key := range slices.Sorted(maps.Keys(declared.Others)) {
		if key != "secrets" {
			return "build に " + key + " は書けません"
		}
	}

	secrets, ok := declared.Others["secrets"]
	if ok && (secrets.Kind != yaml.SequenceNode || slices.ContainsFunc(secrets.Content, isOtherSecret)) {
		return "build の secrets は、別名や source を使わず「- github_token」とだけ書いてください（ほかの値の変化は、イメージの名前に出ません）"
	}

	return ""
}

func isOtherSecret(node *yaml.Node) bool {
	return plainText(*node) != "github_token"
}

func checkRunner(target string, declared map[string]yaml.Node) string {
	const keys = 3

	tag, ok := strings.CutPrefix(plainText(declared["image"]), runnerRepository+target)
	if !ok || !runnerTag.MatchString(tag) {
		return fmt.Sprintf("image は %s%s:${TOOL_IMAGE_TAG:?<案内>} の形で書いてください", runnerRepository, target)
	}

	if plainText(declared["pull_policy"]) != "never" {
		return "pull_policy は never にしてください"
	}

	if declared["build"].Tag != "!reset" {
		return "build は !reset null にしてください（在ると、無いイメージを run が黙って組みます）"
	}

	if len(declared) != keys {
		return "image と pull_policy と build のほかは書けません"
	}

	return ""
}

// plainText は、!reset のような指定が付いた値を空にします。compose がその値を捨てるためです。
func plainText(node yaml.Node) string {
	if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
		return ""
	}

	return node.Value
}
