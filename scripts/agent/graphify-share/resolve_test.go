package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/pkg/xerrors"
)

const (
	resolveTestHead           = "feature/graph"
	resolveTestRelease        = "release/v2.3.0"
	resolveTestRepo           = "example/project"
	resolveFixtureCapMinusOne = 99
	resolveTestMatch          = `{"headRefName":"feature/graph","baseRefName":"production","isCrossRepository":false}`
	resolveTestFork           = `{"headRefName":"feature/graph","baseRefName":"release/v1.0.0","isCrossRepository":true}`
)

var errResolveTestCommand = xerrors.New("CLIの内部診断と秘密の値")

type resolveTestStep struct {
	argv []string
	out  string
	err  error
}

func resolveTestRunner(t *testing.T, steps ...resolveTestStep) commandRunner {
	t.Helper()
	t.Cleanup(func() {
		assert.Empty(t, steps)
	})

	return func(name string, args ...string) (string, error) {
		t.Helper()
		require.NotEmpty(t, steps, "予期しないコマンド: %s %v", name, args)
		step := steps[0]
		steps = steps[1:]
		require.Equal(t, step.argv, append([]string{name}, args...))

		return step.out, step.err
	}
}

func resolveTestPR(head, payload string) resolveTestStep {
	return resolveTestStep{
		argv: []string{
			"gh", "pr", "list", "--repo", "github.com/example/project", "--head=" + head,
			"--state=open", "--limit=100", "--json", "headRefName,baseRefName,isCrossRepository",
		},
		out: payload,
	}
}

func resolveTestCheck(branch string) resolveTestStep {
	return resolveTestStep{argv: []string{"git", "check-ref-format", "refs/heads/" + branch}}
}

func resolveTestUpstream(out string) resolveTestStep {
	return resolveTestStep{
		argv: []string{
			"git", "for-each-ref", "--format=%(refname)%09%(upstream:remotename)%09%(upstream:remoteref)",
			"refs/heads/" + resolveTestHead,
		},
		out: out,
	}
}

func Test_resolveSourceBranch(t *testing.T) {
	t.Parallel()

	t.Run("明示指定をそのまま返す", func(t *testing.T) {
		t.Parallel()

		run := resolveTestRunner(t, resolveTestCheck(resolveTestRelease))
		branch, err := resolveSourceBranch(resolveTestRelease, run)

		require.NoError(t, err)
		assert.Equal(t, resolveTestRelease, branch)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開ブランチでない明示指定はGitHubに照会せず値と許す形を示して失敗する", func(t *testing.T) {
			t.Parallel()

			branch, err := resolveSourceBranch("feature/x", resolveTestRunner(t, resolveTestCheck("feature/x")))

			require.ErrorIs(t, err, errGraphifyOverride)
			assert.Empty(t, branch)
			require.ErrorContains(t, err, `"feature/x"`)
			require.ErrorContains(t, err, "production、release/*、hotfix/*")
		})
	})

	t.Run("失敗時に明示指定を案内してCLIの内部診断は出さない", func(t *testing.T) {
		t.Parallel()

		run := resolveTestRunner(t, resolveTestStep{argv: []string{"git", "branch", "--show-current"}, err: errResolveTestCommand})
		branch, err := resolveSourceBranch("", run)

		require.ErrorIs(t, err, errGraphifyBranchGit)
		assert.Empty(t, branch)
		require.ErrorContains(t, err, "GRAPHIFY_BRANCH")
		assert.NotContains(t, err.Error(), errResolveTestCommand.Error())
	})
}

func Test_graphifySourceBranch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		override string
		steps    []resolveTestStep
		want     string
		err      error
	}{
		{name: "無効な明示指定では作業ブランチを照会しない", override: "-invalid", err: errGraphifyBranchName},
		{
			name:  "公開ブランチを直接採用する",
			steps: []resolveTestStep{{argv: []string{"git", "branch", "--show-current"}, out: resolveTestRelease + "\n"}},
			want:  resolveTestRelease,
		},
		{
			name:  "detached HEADは追跡先にフォールバックしない",
			steps: []resolveTestStep{{argv: []string{"git", "branch", "--show-current"}}},
			err:   errGraphifyDetached,
		},
		{
			name: "作業ブランチのPRをoriginのリポジトリで照会する",
			steps: []resolveTestStep{
				{argv: []string{"git", "branch", "--show-current"}, out: resolveTestHead + "\n"},
				{argv: []string{"git", "remote", "get-url", "origin"}, out: "git@github.com:example/project.git\n"},
				resolveTestPR(resolveTestHead, "["+resolveTestMatch+"]"),
				resolveTestCheck("production"),
			},
			want: "production",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			branch, err := graphifySourceBranch(tc.override, resolveTestRunner(t, tc.steps...))

			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, branch)
		})
	}
}

func Test_validateGraphifyBranch(t *testing.T) {
	t.Parallel()

	t.Run("完全なhead参照として検査する", func(t *testing.T) {
		t.Parallel()

		run := resolveTestRunner(t, resolveTestCheck("hotfix/v2.3.1"))

		require.NoError(t, validateGraphifyBranch("hotfix/v2.3.1", run))
	})

	t.Run("Gitが拒否したブランチ名を無効にする", func(t *testing.T) {
		t.Parallel()

		step := resolveTestCheck("feature/bad ref")
		step.err = errResolveTestCommand

		require.ErrorIs(t, validateGraphifyBranch("feature/bad ref", resolveTestRunner(t, step)), errGraphifyBranchName)
	})

	t.Run("空値と特殊参照をコマンドに渡さない", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"", "@", "HEAD", "-starting-dash", "refs/heads/production"} {
			require.ErrorIs(t, validateGraphifyBranch(name, resolveTestRunner(t)), errGraphifyBranchName)
		}
	})
}

func Test_publishesGraphify(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		branch string
		want   bool
	}{
		{name: "productionは公開対象", branch: "production", want: true},
		{name: "release系統は公開対象", branch: resolveTestRelease, want: true},
		{name: "hotfix系統は公開対象", branch: "hotfix/v2.3.1", want: true},
		{name: "作業ブランチは公開対象外", branch: resolveTestHead},
		{name: "系統名だけでは公開対象外", branch: "release"},
		{name: "空の系統は公開対象外", branch: "hotfix/"},
		{name: "接頭辞の似たブランチは公開対象外", branch: "release-candidate/v2.3.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, publishesGraphify(tc.branch))
		})
	}
}

func Test_originRepository(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		remote string
		err    error
		want   string
	}{
		{name: "HTTPSのoriginを採用", remote: "https://github.com/example/project.git\n", want: resolveTestRepo},
		{name: "SSHのoriginを採用", remote: "git@github.com:example/project.git\n", want: resolveTestRepo},
		{name: "SSHのURL形式を採用", remote: "ssh://git@github.com:22/example/project", want: resolveTestRepo},
		{name: "GitHubのSSH代替ポートを採用", remote: "ssh://git@ssh.github.com:443/example/project", want: resolveTestRepo},
		{name: "異なるホストを拒否", remote: "https://github.com.example.org/example/project"},
		{name: "URL内の資格情報を拒否", remote: "https://secret@github.com/example/project"},
		{name: "origin照会の失敗を返す", err: errResolveTestCommand},
		{name: "所有者を辿るパスを拒否", remote: "https://github.com/example/.."},
		{name: "空のリポジトリ名を拒否", remote: "https://github.com/example/.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := resolveTestRunner(t, resolveTestStep{
				argv: []string{"git", "remote", "get-url", "origin"},
				out:  tc.remote,
				err:  tc.err,
			})
			repository, err := originRepository(run)

			if tc.want == "" {
				require.ErrorIs(t, err, errGraphifyOrigin)
				assert.NotContains(t, err.Error(), "secret")
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, repository)
		})
	}
}

func Test_graphifyBranchFromPRs(t *testing.T) {
	t.Parallel()

	const toStack = `[{"headRefName":"feature/graph","baseRefName":"feature/base","isCrossRepository":false}]`
	const toPublic = `[{"headRefName":"feature/base","baseRefName":"hotfix/v2.3.1","isCrossRepository":false}]`
	const toHead = `[{"headRefName":"feature/base","baseRefName":"feature/graph","isCrossRepository":false}]`

	for _, tc := range []struct {
		name  string
		steps []resolveTestStep
		want  string
		err   error
	}{
		{
			name: "積んだPRを公開対象までたどる",
			steps: []resolveTestStep{
				resolveTestPR(resolveTestHead, toStack), resolveTestCheck("feature/base"),
				resolveTestPR("feature/base", toPublic), resolveTestCheck("hotfix/v2.3.1"),
			},
			want: "hotfix/v2.3.1",
		},
		{
			name: "循環では同じPRを再照会せず停止する",
			steps: []resolveTestStep{
				resolveTestPR(resolveTestHead, toStack), resolveTestCheck("feature/base"),
				resolveTestPR("feature/base", toHead), resolveTestCheck(resolveTestHead),
			},
			err: errGraphifyPRCycle,
		},
		{
			name: "積んだPRの途中で途切れたら追跡先へフォールバックしない",
			steps: []resolveTestStep{
				resolveTestPR(resolveTestHead, toStack), resolveTestCheck("feature/base"),
				resolveTestPR("feature/base", "[]"),
			},
			err: errGraphifyBranch,
		},
		{
			name: "現在ブランチのPRがゼロならoriginの公開追跡先を使う",
			steps: []resolveTestStep{
				resolveTestPR(resolveTestHead, "[]"),
				resolveTestUpstream("refs/heads/feature/graph\torigin\trefs/heads/release/v2.3.0\n"),
				resolveTestCheck(resolveTestRelease),
			},
			want: resolveTestRelease,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			branch, err := graphifyBranchFromPRs(resolveTestHead, resolveTestRepo, resolveTestRunner(t, tc.steps...))

			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.want, branch)
		})
	}
}

func Test_graphifyPRBase(t *testing.T) {
	t.Parallel()

	const otherHead = `{"headRefName":"feature/graph/sub","baseRefName":"release/v1.0.0","isCrossRepository":false}`
	const missingCrossRepository = `[{"headRefName":"feature/graph","baseRefName":"production"}]`

	t.Run("同名のforkと前方一致するheadを除外する", func(t *testing.T) {
		t.Parallel()

		payload := "[" + resolveTestFork + "," + otherHead + "," + resolveTestMatch + "]"
		run := resolveTestRunner(t, resolveTestPR(resolveTestHead, payload), resolveTestCheck("production"))
		branch, err := graphifyPRBase(resolveTestHead, resolveTestRepo, run)

		require.NoError(t, err)
		assert.Equal(t, "production", branch)
	})

	t.Run("同じベースを指す複数PRも曖昧とする", func(t *testing.T) {
		t.Parallel()

		payload := "[" + resolveTestMatch + "," + resolveTestMatch + "]"
		run := resolveTestRunner(t, resolveTestPR(resolveTestHead, payload), resolveTestCheck("production"))
		branch, err := graphifyPRBase(resolveTestHead, resolveTestRepo, run)

		require.ErrorIs(t, err, errGraphifyMultiplePR)
		assert.Empty(t, branch)
	})

	t.Run("上限に達した一覧から候補を確定しない", func(t *testing.T) {
		t.Parallel()

		payload := "[" + strings.Repeat(resolveTestFork+",", resolveFixtureCapMinusOne) + resolveTestMatch + "]"
		run := resolveTestRunner(t, resolveTestPR(resolveTestHead, payload))
		branch, err := graphifyPRBase(resolveTestHead, resolveTestRepo, run)

		require.ErrorIs(t, err, errGraphifyPRLimit)
		assert.Empty(t, branch)
	})

	t.Run("不正なJSONや欠けた属性はゼロ件にしない", func(t *testing.T) {
		t.Parallel()

		for _, payload := range []string{"not-json", "null", missingCrossRepository} {
			run := resolveTestRunner(t, resolveTestPR(resolveTestHead, payload))
			branch, err := graphifyPRBase(resolveTestHead, resolveTestRepo, run)

			require.ErrorIs(t, err, errGraphifyPRResponse)
			assert.Empty(t, branch)
		}
	})

	t.Run("照会失敗をゼロ件にしない", func(t *testing.T) {
		t.Parallel()

		step := resolveTestPR(resolveTestHead, "")
		step.err = errResolveTestCommand
		branch, err := graphifyPRBase(resolveTestHead, resolveTestRepo, resolveTestRunner(t, step))

		require.ErrorIs(t, err, errGraphifyPRLookup)
		assert.Empty(t, branch)
	})
}

func Test_graphifyOriginUpstream(t *testing.T) {
	t.Parallel()

	t.Run("前方一致するローカル参照と別リモートの追跡先を除外する", func(t *testing.T) {
		t.Parallel()

		run := resolveTestRunner(t, resolveTestUpstream("refs/heads/feature/graph/sub\torigin\trefs/heads/production\n"+
			"refs/heads/feature/graph\tupstream\trefs/heads/release/v1.0.0\n"))
		branch, err := graphifyOriginUpstream(resolveTestHead, run)

		require.ErrorIs(t, err, errGraphifyBranch)
		assert.Empty(t, branch)
	})

	t.Run("originでも非公開の追跡先は採用しない", func(t *testing.T) {
		t.Parallel()

		run := resolveTestRunner(t, resolveTestUpstream("refs/heads/feature/graph\torigin\trefs/heads/feature/another\n"))
		branch, err := graphifyOriginUpstream(resolveTestHead, run)

		require.ErrorIs(t, err, errGraphifyBranch)
		assert.Empty(t, branch)
	})

	t.Run("Git照会の失敗は候補なしと区別する", func(t *testing.T) {
		t.Parallel()

		step := resolveTestUpstream("")
		step.err = errResolveTestCommand
		branch, err := graphifyOriginUpstream(resolveTestHead, resolveTestRunner(t, step))

		require.ErrorIs(t, err, errGraphifyBranchGit)
		assert.Empty(t, branch)
	})
}
