package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testArtifactRepo   = "Owner/Repo"
	testArtifactBranch = "release/v2.3.0"
	testArtifactCommit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testArtifactGraph  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testArtifactPin    = "abcdef012345"
	testArtifactTime   = "2026-12-25T17:43:00Z"
	testArtifactTool   = "0.9.130"

	currentProvenance = `{"version":2,"repository":"Owner/Repo","branch":"release/v2.3.0","workflow":"graphify-sync.yaml",
"runId":12,"runAttempt":1,"sourceCommit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
"graphCommit":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","promptPin":"abcdef012345","semanticCommit":null,
"semanticDiffBaseCommit":null,"graphifyVersion":"0.9.130","generatedAt":"2026-12-25T17:43:00Z"}`
	publishedProvenance = `{"version":1,"repository":"Owner/Repo","branch":"release/v2.3.0","workflow":"graphify-sync.yaml",
"runId":12,"runAttempt":1,"sourceCommit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
"graphCommit":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","promptPin":"138b3f7aa743",
"semanticCommit":"1b29f120b6a15917baa8945151d241b57755a6d2",
"semanticDiffBaseCommit":"1b29f120b6a15917baa8945151d241b57755a6d2"}`
)

func Test_fetchArtifact(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("互換性のない seed は飛ばした理由を出力して一つ前へ進む", func(t *testing.T) {
			t.Parallel()
			checkIncompatibleSeedFallback(t)
		})
		t.Run("最新成功成果物が期限切れなら飛ばしたrunを出力して有効な旧成果物を選ぶ", func(t *testing.T) {
			t.Parallel()
			checkExpiredArtifactFallback(t)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("取得候補が無い場合は共有先を作らず欠落を返す", func(t *testing.T) {
			t.Parallel()
			checkNoArtifactDestination(t)
		})
		t.Run("履歴上の最新seedのpinが異なれば古い候補を取得せず走査を打ち切る", func(t *testing.T) {
			t.Parallel()
			checkPinChangedSeedStopsScan(t)
		})
		t.Run("全候補が成果物なしで照会上限に達した場合は基点なしと扱わない", func(t *testing.T) {
			t.Parallel()
			checkArtifactRunLimit(t)
		})
		t.Run("認証に失敗した場合は別の候補へ切り替えず取得済み版を残す", func(t *testing.T) {
			t.Parallel()
			checkUnauthorizedArtifactFallback(t)
		})
		t.Run("定義していない成果物名は照会前に拒否する", func(t *testing.T) {
			t.Parallel()
			checkUnknownArtifactName(t)
		})
		t.Run("ほかの取得が実行中なら照会せずに失敗する", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			lock, err := lockArtifactDestination(destination)
			require.NoError(t, err)
			t.Cleanup(func() { _ = lock.Close() })

			_, err = fetchArtifact(nil, testArtifactRepo, testArtifactBranch, userGraphArtifact, destination, nil, io.Discard)
			require.ErrorContains(t, err, "他の取得処理が実行中")
		})
		t.Run("保存先にできない場所は照会前に拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := fetchArtifact(nil, testArtifactRepo, testArtifactBranch, userGraphArtifact, ".", nil, io.Discard)
			require.ErrorIs(t, err, errArtifactDestination)
		})
		t.Run("中断した交換の退避先が不明なら照会せずに失敗する", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			writeArtifactTestFile(t, destination+".previous", "unrelated", "keep")

			_, err := fetchArtifact(nil, testArtifactRepo, testArtifactBranch, userGraphArtifact, destination, nil, io.Discard)
			require.ErrorIs(t, err, errArtifactDestination)
		})
		t.Run("runの一覧を照会できなければ成果物なしと扱わない", func(t *testing.T) {
			t.Parallel()
			run := func(string, ...string) (string, error) { return "", xerrors.New("gh failed") }

			_, err := fetchArtifact(run, testArtifactRepo, testArtifactBranch, userGraphArtifact,
				filepath.Join(t.TempDir(), "shared"), nil, io.Discard)
			require.ErrorIs(t, err, errArtifactRunList)
		})
	})
}

func checkIncompatibleSeedFallback(t *testing.T) {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "seed")
	old := sampleArtifactRun()
	newer := old
	newer.ID++
	newer.CreatedAt = newer.CreatedAt.Add(time.Hour)
	writeArtifactFixture(t, destination, old, seedGraphArtifact)
	run := func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			if args[5] == old.Workflow {
				return artifactJSON(t, []artifactRun{newer, old}), nil
			}
			return "[]", nil
		}
		item := old
		if args[2] == "13" {
			item = newer
		}
		writeArtifactFixture(t, args[8], item, seedGraphArtifact)
		return "", nil
	}
	compatible := func(p shareProvenance) error {
		if p.RunID == newer.ID {
			return errSeedIncompatible
		}
		return nil
	}

	var out bytes.Buffer
	got, err := fetchArtifact(run, testArtifactRepo, testArtifactBranch, seedGraphArtifact, destination, compatible, &out)
	require.NoError(t, err)
	assert.Equal(t, old.ID, got.RunID)
	assert.Equal(t, "飛ばした run 13 (graphify-sync.yaml): seed の生成元が現在のコミット履歴に含まれません\n", out.String())
}

func checkPinChangedSeedStopsScan(t *testing.T) {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "seed")
	old := sampleArtifactRun()
	newer := old
	newer.ID++
	newer.CreatedAt = newer.CreatedAt.Add(time.Hour)
	writeArtifactFixture(t, destination, old, seedGraphArtifact)
	before, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
	require.NoError(t, err)
	var downloads []string
	run := func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			if args[5] == old.Workflow {
				return artifactJSON(t, []artifactRun{newer, old}), nil
			}
			return "[]", nil
		}
		downloads = append(downloads, args[2])
		writeArtifactFixture(t, args[8], newer, seedGraphArtifact)
		return "", nil
	}
	compatible := func(shareProvenance) error { return errSeedPinChanged }

	_, err = fetchArtifact(run, testArtifactRepo, testArtifactBranch, seedGraphArtifact, destination, compatible, io.Discard)
	require.ErrorIs(t, err, errSeedPinChanged)
	assert.Equal(t, []string{"13"}, downloads)
	after, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func checkExpiredArtifactFallback(t *testing.T) {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "shared")
	oldRun := sampleArtifactRun()
	newRun := oldRun
	newRun.ID++
	newRun.CreatedAt = newRun.CreatedAt.Add(time.Hour)
	newRun.Workflow = "graphify-extract.yaml"
	var downloaded []string
	run := func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			if args[5] == oldRun.Workflow {
				return artifactJSON(t, []artifactRun{oldRun}), nil
			}
			return artifactJSON(t, []artifactRun{newRun}), nil
		}
		downloaded = append(downloaded, args[2])
		if args[2] == "13" {
			return "no valid artifacts found to download\n", xerrors.New("gh failed")
		}
		writeArtifactFixture(t, args[8], oldRun, userGraphArtifact)
		return "", nil
	}

	var out bytes.Buffer
	got, err := fetchArtifact(run, testArtifactRepo, testArtifactBranch, userGraphArtifact, destination, nil, &out)
	require.NoError(t, err)
	assert.Equal(t, []string{"13", "12"}, downloaded)
	assert.Equal(t, "飛ばした run 13 (graphify-extract.yaml): 成果物が無いか、保存期限を過ぎています\n", out.String())
	assert.Equal(t, oldRun.ID, got.RunID)
	assert.FileExists(t, filepath.Join(destination, graphArtifactFile))
}

func checkNoArtifactDestination(t *testing.T) {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "shared")
	run := func(_ string, _ ...string) (string, error) { return "[]", nil }

	_, err := fetchArtifact(run, testArtifactRepo, testArtifactBranch, userGraphArtifact, destination, nil, io.Discard)
	require.ErrorIs(t, err, errNoArtifact)
	assert.NoDirExists(t, destination)
}

func checkArtifactRunLimit(t *testing.T) {
	t.Helper()
	item := sampleArtifactRun()
	runs := make([]artifactRun, artifactRunLimit)
	for i := range runs {
		runs[i] = item
		runs[i].ID += int64(i)
	}
	run := func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			return artifactJSON(t, runs), nil
		}
		return "no valid artifacts found to download", xerrors.New("gh failed")
	}

	_, err := fetchArtifact(run, testArtifactRepo, testArtifactBranch, userGraphArtifact, filepath.Join(t.TempDir(), "shared"), nil, io.Discard)
	require.ErrorIs(t, err, errArtifactRunLimit)
}

func checkUnauthorizedArtifactFallback(t *testing.T) {
	t.Helper()
	destination := t.TempDir()
	item := sampleArtifactRun()
	writeArtifactFixture(t, destination, item, userGraphArtifact)
	before, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
	require.NoError(t, err)
	newer := item
	newer.ID++
	newer.CreatedAt = newer.CreatedAt.Add(time.Hour)
	var downloads []string
	run := func(_ string, args ...string) (string, error) {
		if args[1] == "list" {
			if args[5] == item.Workflow {
				return artifactJSON(t, []artifactRun{newer, item}), nil
			}
			return "[]", nil
		}
		downloads = append(downloads, args[2])
		return "HTTP 403 with private details", xerrors.New("gh failed")
	}

	_, err = fetchArtifact(run, testArtifactRepo, testArtifactBranch, userGraphArtifact, destination, nil, io.Discard)
	require.ErrorIs(t, err, errArtifactDownload)
	assert.NotContains(t, err.Error(), "private details")
	assert.Equal(t, []string{"13"}, downloads)
	after, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func checkUnknownArtifactName(t *testing.T) {
	t.Helper()
	_, err := fetchArtifact(nil, testArtifactRepo, testArtifactBranch, "unknown", t.TempDir(), nil, io.Discard)
	require.ErrorIs(t, err, errArtifactName)
}

func Test_listArtifactRuns(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("公開Workflowの成功実行を時刻と実行IDの降順に並べる", func(t *testing.T) {
			t.Parallel()
			first := sampleArtifactRun()
			second := first
			second.ID++
			second.Event = "workflow_dispatch"
			prRun := first
			prRun.Event = "pull_request"
			run := func(name string, args ...string) (string, error) {
				assert.Equal(t, "gh", name)
				assert.Equal(t, "release/v2.3.0", args[7])
				if args[5] == artifactWorkflows[0] {
					return artifactJSON(t, []artifactRun{first, prRun}), nil
				}
				return artifactJSON(t, []artifactRun{second}), nil
			}

			got, truncated, err := listArtifactRuns(run, testArtifactRepo, testArtifactBranch)
			require.NoError(t, err)
			assert.Equal(t, []artifactRun{withTestArtifactWorkflow(second, artifactWorkflows[1]), first}, got)
			assert.False(t, truncated)
		})
		t.Run("片方のWorkflowだけが上限に達しても照会上限として扱う", func(t *testing.T) {
			t.Parallel()
			runs := make([]artifactRun, artifactRunLimit)
			for i := range runs {
				runs[i] = sampleArtifactRun()
			}
			run := func(_ string, args ...string) (string, error) {
				if args[5] == artifactWorkflows[0] {
					return artifactJSON(t, runs), nil
				}
				return "[]", nil
			}

			_, truncated, err := listArtifactRuns(run, testArtifactRepo, testArtifactBranch)
			require.NoError(t, err)
			assert.True(t, truncated)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("一覧照会の診断には機密を含み得る出力を載せない", func(t *testing.T) {
			t.Parallel()
			run := func(_ string, _ ...string) (string, error) { return "hidden", xerrors.New("hidden") }
			_, _, err := listArtifactRuns(run, testArtifactRepo, testArtifactBranch)
			require.ErrorIs(t, err, errArtifactRunList)
			assert.NotContains(t, err.Error(), "hidden")
		})
		t.Run("一覧ではない応答は成果物なしと扱わない", func(t *testing.T) {
			t.Parallel()
			run := func(_ string, _ ...string) (string, error) { return "null", nil }
			_, _, err := listArtifactRuns(run, testArtifactRepo, testArtifactBranch)
			require.ErrorIs(t, err, errArtifactRunResponse)
		})
		t.Run("要求したrefと異なるrunは採用しない", func(t *testing.T) {
			t.Parallel()
			item := sampleArtifactRun()
			item.Branch = "production"
			run := func(_ string, _ ...string) (string, error) { return artifactJSON(t, []artifactRun{item}), nil }
			_, _, err := listArtifactRuns(run, testArtifactRepo, testArtifactBranch)
			require.ErrorIs(t, err, errArtifactRunResponse)
		})
	})
}

func Test_validListedArtifactRun(t *testing.T) {
	t.Parallel()
	corrupted := func(corrupt func(*artifactRun)) artifactRun {
		item := sampleArtifactRun()
		corrupt(&item)
		return item
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("成功した同じブランチのrunを有効と判定する", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validListedArtifactRun(sampleArtifactRun(), testArtifactBranch))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("結論が成功以外なら無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.Conclusion = "failure" })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
		t.Run("ブランチが不一致なら無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.Branch = "production" })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
		t.Run("実行IDが無ければ無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.ID = 0 })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
		t.Run("再実行番号が無ければ無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.Attempt = 0 })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
		t.Run("作成日時が無ければ無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.CreatedAt = time.Time{} })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
		t.Run("コミットSHAが不正なら無効と判定する", func(t *testing.T) {
			t.Parallel()
			item := corrupted(func(run *artifactRun) { run.Commit = "invalid" })
			assert.False(t, validListedArtifactRun(item, testArtifactBranch))
		})
	})
}

func Test_fetchArtifactRun(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("実行IDと再実行番号が一致する成果物を指定した保存先に置く", func(t *testing.T) {
			t.Parallel()
			item := sampleArtifactRun()
			item.Attempt = 2
			destination := filepath.Join(t.TempDir(), "shared")
			run := func(name string, args ...string) (string, error) {
				assert.Equal(t, "gh", name)
				assert.Equal(t, []string{"run", "download", "12", "--repo", testArtifactRepo, "--name", "graphify-2", "--dir"}, args[:8])
				writeArtifactFixture(t, args[8], item, userGraphArtifact)
				return "", nil
			}

			got, err := fetchArtifactRun(run, item, testArtifactRepo, userGraphArtifact, destination, nil)
			require.NoError(t, err)
			assert.Equal(t, 2, got.Provenance.RunAttempt)
			assert.FileExists(t, filepath.Join(destination, metadataArtifactFile))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("別の成果物しか無いrunは欠落として返す", func(t *testing.T) {
			t.Parallel()
			run := func(_ string, _ ...string) (string, error) {
				return "no artifact matches any of the names or patterns provided", xerrors.New("missing")
			}
			_, err := fetchArtifactRun(run, sampleArtifactRun(), testArtifactRepo, userGraphArtifact, t.TempDir(), nil)
			require.ErrorIs(t, err, errNoArtifact)
		})
		t.Run("破損した新成果物が保存済み版を置き換えない", func(t *testing.T) {
			t.Parallel()
			item := sampleArtifactRun()
			destination := t.TempDir()
			writeArtifactFixture(t, destination, item, userGraphArtifact)
			before, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
			require.NoError(t, err)
			run := func(_ string, args ...string) (string, error) {
				writeArtifactTestFile(t, args[8], provenanceArtifactFile, "{")
				return "", nil
			}
			_, err = fetchArtifactRun(run, item, testArtifactRepo, userGraphArtifact, destination, nil)
			require.ErrorIs(t, err, errArtifactInvalid)
			after, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	})
}

func Test_validateDownloadedArtifact(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ホストを指定しても同じリポジトリの生成元を受け付ける", func(t *testing.T) {
			t.Parallel()
			item := sampleArtifactRun()
			dir := t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)

			got, err := validateDownloadedArtifact(dir, userGraphArtifact, "github.com/owner/repo", item)
			require.NoError(t, err)
			assert.Equal(t, testArtifactGraph, got.GraphCommit)
		})
		t.Run("配布済みのversion1をそのまま受け付ける", func(t *testing.T) {
			t.Parallel()
			got, err := validateRewrittenProvenance(t, func(map[string]any) {}, publishedProvenance)
			require.NoError(t, err)
			assert.Equal(t, 1, got.Version)
			require.NotNil(t, got.SemanticCommit)
			assert.Equal(t, "1b29f120b6a15917baa8945151d241b57755a6d2", *got.SemanticCommit)
		})
		t.Run("意味の層を持たないversion2を受け付ける", func(t *testing.T) {
			t.Parallel()
			got, err := validateRewrittenProvenance(t, func(p map[string]any) { p["promptPin"] = nil }, currentProvenance)
			require.NoError(t, err)
			assert.Nil(t, got.PromptPin)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("旧attemptの生成元を今回のrunに流用できない", func(t *testing.T) {
			t.Parallel()
			item := sampleArtifactRun()
			dir := t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			item.Attempt++
			_, err := validateDownloadedArtifact(dir, userGraphArtifact, testArtifactRepo, item)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("リポジトリが異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["repository"] = "Owner/Other" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("ブランチが異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["branch"] = "production" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("Workflowが異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["workflow"] = "graphify-extract.yaml" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("runIdが異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["runId"] = 13 }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("runIdが文字列なら拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["runId"] = "12" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("検証したコミットが異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["sourceCommit"] = strings.Repeat("c", 40) }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("グラフの生成元が実体と異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["graphCommit"] = strings.Repeat("c", 40) }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("グラフの生成元が実体と一致していてもコミットでなければ拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, graphArtifactFile, `{"built_at_commit":"main","nodes":[],"links":[]}`)
			writeArtifactTestFile(t, dir, provenanceArtifactFile, strings.Replace(currentProvenance, testArtifactGraph, "main", 1))
			_, err := validateDownloadedArtifact(dir, userGraphArtifact, testArtifactRepo, item)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("pinの形式が不正なら拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["promptPin"] = "invalid" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("意味抽出元がコミットでなければ拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["semanticCommit"] = "main" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("意味抽出の差分基準がコミットでなければ拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["semanticDiffBaseCommit"] = "main" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("version2でGraphifyの版が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["graphifyVersion"] = nil }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("version2で生成時刻が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["generatedAt"] = nil }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("versionが無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["version"] = nil }, currentProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("version1でpinがnullなら拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) {
				p["promptPin"], p["semanticCommit"], p["semanticDiffBaseCommit"] = nil, nil, nil
			}, publishedProvenance)
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("知らないversionは形が変わっていてもbaseの取り込みを案内して拒否する", func(t *testing.T) {
			t.Parallel()
			_, err := validateRewrittenProvenance(t, func(p map[string]any) { p["version"], p["runId"] = 3, "12" }, currentProvenance)
			require.ErrorIs(t, err, errArtifactVersion)
			require.ErrorContains(t, err, "base を取り込んでください")
			assert.NotErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("生成元のシンボリックリンクを読まない", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "outside.json"), filepath.Join(dir, provenanceArtifactFile)))
			_, err := validateDownloadedArtifact(dir, userGraphArtifact, testArtifactRepo, sampleArtifactRun())
			require.ErrorIs(t, err, errArtifactInvalid)
		})
		t.Run("取得先のディレクトリが無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := validateDownloadedArtifact(filepath.Join(t.TempDir(), "absent"), userGraphArtifact, testArtifactRepo, sampleArtifactRun())
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
		t.Run("生成元が正しくても共有対象外のファイルがあれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, "settings.json", "{}")

			_, err := validateDownloadedArtifact(dir, userGraphArtifact, testArtifactRepo, item)
			require.ErrorIs(t, err, errArtifactInvalid)
			require.ErrorContains(t, err, "共有対象外")
		})
	})
}

func validateRewrittenProvenance(t *testing.T, rewrite func(map[string]any), base string) (shareProvenance, error) {
	t.Helper()
	item, dir := sampleArtifactRun(), t.TempDir()
	writeArtifactFixture(t, dir, item, userGraphArtifact)
	var fields map[string]any
	require.NoError(t, json.Unmarshal([]byte(base), &fields))
	rewrite(fields)
	writeArtifactTestFile(t, dir, provenanceArtifactFile, artifactJSON(t, fields))

	return validateDownloadedArtifact(dir, userGraphArtifact, testArtifactRepo, item)
}

func Test_skipReason(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("成果物が無いrunは欠落か期限切れと説明する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "成果物が無いか、保存期限を過ぎています", skipReason(errNoArtifact))
		})
		t.Run("履歴外のseedは非互換の理由を説明する", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, errSeedIncompatible.Error(), skipReason(errSeedIncompatible))
		})
	})
}

func Test_checkProvenanceKeys(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, contents string) error {
		t.Helper()
		dir := t.TempDir()
		writeArtifactTestFile(t, dir, provenanceArtifactFile, contents)
		return checkProvenanceKeys(testArtifactRoot(t, dir))
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("version2は意味の層の欄がnullでも受け付ける", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, check(t, `{"version":2,"promptPin":null,"semanticCommit":null,"semanticDiffBaseCommit":null}`))
		})
		t.Run("version1には意味の層の欄を求めない", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, check(t, `{"version":1}`))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("version2にpinの欄が無ければ意味の層なしとせず拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, check(t, `{"version":2,"semanticCommit":null,"semanticDiffBaseCommit":null}`), errArtifactInvalid)
		})
		t.Run("version2に意味抽出元の欄が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, check(t, `{"version":2,"promptPin":null,"semanticDiffBaseCommit":null}`), errArtifactInvalid)
		})
		t.Run("version2に差分基準の欄が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, check(t, `{"version":2,"promptPin":null,"semanticCommit":null}`), errArtifactInvalid)
		})
		t.Run("知らないversionなら欄を調べずbaseの取り込みを案内する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, check(t, `{"version":3}`), errArtifactVersion)
		})
		t.Run("JSONとして読めなければ拒否する", func(t *testing.T) {
			t.Parallel()
			require.Error(t, check(t, `{`))
		})
	})
}

func Test_validProvenanceFormat(t *testing.T) {
	t.Parallel()
	current := func(change func(*shareProvenance)) shareProvenance {
		p := shareProvenance{Version: 2, GraphifyVersion: testArtifactTool, GeneratedAt: testArtifactTime}
		change(&p)
		return p
	}
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("version2は版とUTCの秒までの時刻があれば受け付ける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validProvenanceFormat(current(func(*shareProvenance) {})))
		})
		t.Run("version1は版と時刻が無くても受け付ける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validProvenanceFormat(shareProvenance{Version: 1, PromptPin: new(testArtifactPin)}))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("時差の表記を持つ時刻を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(current(func(p *shareProvenance) { p.GeneratedAt = "2026-12-26T02:43:00+09:00" })))
		})
		t.Run("小数秒を持つ時刻を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(current(func(p *shareProvenance) { p.GeneratedAt = "2026-12-25T17:43:00.5Z" })))
		})
		t.Run("実在しない日付を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(current(func(p *shareProvenance) { p.GeneratedAt = "2026-02-30T00:00:00Z" })))
		})
		t.Run("要求の行のままの版を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(current(func(p *shareProvenance) { p.GraphifyVersion = "graphifyy==0.9.130" })))
		})
		t.Run("pinがnullのversion1を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(shareProvenance{Version: 1}))
		})
		t.Run("Graphifyの版だけを持つversion1を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(shareProvenance{
				Version: 1, PromptPin: new(testArtifactPin), GraphifyVersion: testArtifactTool,
			}))
		})
		t.Run("生成時刻だけを持つversion1を拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(shareProvenance{
				Version: 1, PromptPin: new(testArtifactPin), GeneratedAt: testArtifactTime,
			}))
		})
		t.Run("versionが0なら拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validProvenanceFormat(current(func(p *shareProvenance) { p.Version = 0 })))
		})
	})
}

func Test_validSemanticProvenance(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("意味の欄がすべてnullなら受け付ける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validSemanticProvenance(shareProvenance{}))
		})
		t.Run("pinだけがあれば未抽出として受け付ける", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validSemanticProvenance(shareProvenance{PromptPin: new(testArtifactPin)}))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("pinが無いのに意味抽出元があれば拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validSemanticProvenance(shareProvenance{SemanticCommit: new(testArtifactCommit)}))
		})
		t.Run("pinが無いのに差分基準があれば拒否する", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validSemanticProvenance(shareProvenance{SemanticDiffBaseCommit: new(testArtifactCommit)}))
		})
		t.Run("空文字のpinをnullと同じに扱わない", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validSemanticProvenance(shareProvenance{PromptPin: new("")}))
		})
	})
}

func Test_validateArtifactFiles(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("seedではpinと同じ名前空間の意味キャッシュを受け付ける", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			commit := item.Commit
			provenance := shareProvenance{PromptPin: new(testArtifactPin), SemanticCommit: &commit}
			writeArtifactTestFile(t, dir, "cache/semantic/p"+testArtifactPin+"/"+strings.Repeat("a", 64)+".json", "{}")
			require.NoError(t, validateArtifactFiles(testArtifactRoot(t, dir), seedGraphArtifact, provenance))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("意味抽出済みseedにキャッシュが無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			commit := item.Commit
			provenance := shareProvenance{PromptPin: new(testArtifactPin), SemanticCommit: &commit}
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), seedGraphArtifact, provenance), errArtifactInvalid)
		})
		t.Run("利用者用の成果物に意味キャッシュがあれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, "cache/semantic/p"+testArtifactPin+"/"+strings.Repeat("a", 64)+".json", "{}")
			p := shareProvenance{PromptPin: new(testArtifactPin)}
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), userGraphArtifact, p), errArtifactInvalid)
		})
		t.Run("pinの無いseedに意味キャッシュがあれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			writeArtifactTestFile(t, dir, "cache/semantic/p"+testArtifactPin+"/"+strings.Repeat("a", 64)+".json", "{}")
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), seedGraphArtifact, shareProvenance{}), errArtifactInvalid)
		})
		t.Run("共有対象外のローカル設定に似たファイルがあれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, ".graphify_python", "local")
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), userGraphArtifact, shareProvenance{}), errArtifactInvalid)
		})
		t.Run("利用者用の成果物に余分なmanifestがあれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), userGraphArtifact, shareProvenance{}), errArtifactInvalid)
		})
		t.Run("同じ名前の生成元ファイルがシンボリックリンクなら拒否する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, os.Symlink("other.json", filepath.Join(dir, provenanceArtifactFile)))
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, dir), userGraphArtifact, shareProvenance{}), errArtifactInvalid)
		})
		t.Run("必須ファイルを欠く成果物は拒否する", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, validateArtifactFiles(testArtifactRoot(t, t.TempDir()), userGraphArtifact, shareProvenance{}), errArtifactInvalid)
		})
	})
}

func Test_newArtifactFiles(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("利用者用の成果物には、manifestもキャッシュの置き場も持たせない", func(t *testing.T) {
			t.Parallel()
			files := newArtifactFiles(userGraphArtifact, shareProvenance{PromptPin: new(testArtifactPin)})
			assert.Equal(t, map[string]bool{
				graphArtifactFile: false, metadataArtifactFile: false, provenanceArtifactFile: false,
			}, files.required)
			assert.Empty(t, files.cacheDir)
		})
		t.Run("seedにはmanifestを求め、pinがあるときだけキャッシュの置き場を持たせる", func(t *testing.T) {
			t.Parallel()
			files := newArtifactFiles(seedGraphArtifact, shareProvenance{PromptPin: new(testArtifactPin)})
			assert.Contains(t, files.required, manifestArtifactFile)
			assert.Equal(t, "cache/semantic/p"+testArtifactPin, files.cacheDir)
			assert.Empty(t, newArtifactFiles(seedGraphArtifact, shareProvenance{}).cacheDir)
		})
	})
}

func Test_artifactFiles_accept(t *testing.T) {
	t.Parallel()
	entryOf := func(t *testing.T, name string) fs.DirEntry {
		t.Helper()
		root := t.TempDir()
		writeArtifactTestFile(t, root, name, "{}")
		info, err := os.Lstat(filepath.Join(root, name))
		require.NoError(t, err)

		return fs.FileInfoToDirEntry(info)
	}
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("必須のファイルを、見つけたものとして記録する", func(t *testing.T) {
			t.Parallel()
			files := newArtifactFiles(userGraphArtifact, shareProvenance{})
			require.NoError(t, files.accept(graphArtifactFile, entryOf(t, graphArtifactFile)))
			assert.True(t, files.required[graphArtifactFile])
			assert.False(t, files.required[metadataArtifactFile])
		})
		t.Run("キャッシュは、置き場だけでなくファイルがあるときに記録する", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			files := newArtifactFiles(seedGraphArtifact, shareProvenance{PromptPin: new(testArtifactPin)})
			info, err := os.Lstat(root)
			require.NoError(t, err)
			require.NoError(t, files.accept(files.cacheDir, fs.FileInfoToDirEntry(info)))
			assert.False(t, files.hasCache)
			cache := files.cacheDir + "/" + strings.Repeat("a", 64) + ".json"
			require.NoError(t, files.accept(cache, entryOf(t, cache)))
			assert.True(t, files.hasCache)
			require.NoError(t, files.accept(files.cacheDir, fs.FileInfoToDirEntry(info)))
			assert.True(t, files.hasCache)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("共有の対象でないファイルを拒否する", func(t *testing.T) {
			t.Parallel()
			files := newArtifactFiles(userGraphArtifact, shareProvenance{})
			require.ErrorIs(t, files.accept("other.json", entryOf(t, "other.json")), errArtifactInvalid)
		})
	})
}

func Test_validateArtifactJSON(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("検証対象のコミットと実際のグラフ生成元が異なっても記録が合えば受け付ける", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			p := shareProvenance{SourceCommit: testArtifactCommit, GraphCommit: testArtifactGraph}

			require.NoError(t, validateArtifactJSON(testArtifactRoot(t, dir), seedGraphArtifact, p))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("グラフ実体と生成元が異なれば拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: item.Commit}), errArtifactInvalid)
		})
		t.Run("壊れた交換用メタデータを拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, metadataArtifactFile, "{")
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("nullのmanifestをseedとして受け付けない", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			writeArtifactTestFile(t, dir, manifestArtifactFile, "null")
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), seedGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("グラフにノードの一覧が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, graphArtifactFile, `{"built_at_commit":"`+testArtifactGraph+`","nodes":{},"links":[]}`)
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("グラフがJSONでなければ拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, graphArtifactFile, "{")
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("交換形式の版が無いメタデータを拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, metadataArtifactFile, "{}")
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("JSONでないmanifestをseedとして受け付けない", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, seedGraphArtifact)
			writeArtifactTestFile(t, dir, manifestArtifactFile, "[")
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), seedGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
		t.Run("グラフに辺の一覧が無ければ拒否する", func(t *testing.T) {
			t.Parallel()
			item, dir := sampleArtifactRun(), t.TempDir()
			writeArtifactFixture(t, dir, item, userGraphArtifact)
			writeArtifactTestFile(t, dir, graphArtifactFile, `{"built_at_commit":"`+testArtifactGraph+`","nodes":[]}`)
			require.ErrorIs(t, validateArtifactJSON(testArtifactRoot(t, dir), userGraphArtifact,
				shareProvenance{GraphCommit: testArtifactGraph}), errArtifactInvalid)
		})
	})
}

func Test_isSeedCacheEntry(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("pinディレクトリと配下のキャッシュJSONだけを受け付ける", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := "cache/semantic/p" + testArtifactPin
			file := dir + "/" + strings.Repeat("a", 64) + ".json"
			writeArtifactTestFile(t, root, file, "{}")
			directoryInfo, err := os.Lstat(filepath.Join(root, dir))
			require.NoError(t, err)
			fileInfo, err := os.Lstat(filepath.Join(root, file))
			require.NoError(t, err)
			assert.True(t, isSeedCacheEntry(dir, dir, fs.FileInfoToDirEntry(directoryInfo)))
			assert.True(t, isSeedCacheEntry(file, dir, fs.FileInfoToDirEntry(fileInfo)))
		})
		t.Run("ハッシュ先頭2文字のシャード配下のキャッシュJSONを受け付ける", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := "cache/semantic/p" + testArtifactPin
			shard := dir + "/ab"
			file := shard + "/ab" + strings.Repeat("c", 62) + ".json"
			writeArtifactTestFile(t, root, file, "{}")
			shardInfo, err := os.Lstat(filepath.Join(root, shard))
			require.NoError(t, err)
			fileInfo, err := os.Lstat(filepath.Join(root, file))
			require.NoError(t, err)
			assert.True(t, isSeedCacheEntry(shard, dir, fs.FileInfoToDirEntry(shardInfo)))
			assert.True(t, isSeedCacheEntry(file, dir, fs.FileInfoToDirEntry(fileInfo)))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("異なるpinとJSON以外のファイルを拒否する", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := "cache/semantic/p" + testArtifactPin
			file := dir + "/local.txt"
			writeArtifactTestFile(t, root, file, "local")
			info, err := os.Lstat(filepath.Join(root, file))
			require.NoError(t, err)
			entry := fs.FileInfoToDirEntry(info)

			assert.False(t, isSeedCacheEntry(file, dir, entry))
			assert.False(t, isSeedCacheEntry("cache/semantic/pdifferent/"+strings.Repeat("a", 64)+".json", dir, entry))
		})
		t.Run("シャード名と一致しないキャッシュJSONとシャード規則外のディレクトリを拒否する", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := "cache/semantic/p" + testArtifactPin
			file := dir + "/ab/" + strings.Repeat("c", 64) + ".json"
			other := dir + "/other"
			writeArtifactTestFile(t, root, file, "{}")
			require.NoError(t, os.MkdirAll(filepath.Join(root, other), 0o750))
			fileInfo, err := os.Lstat(filepath.Join(root, file))
			require.NoError(t, err)
			otherInfo, err := os.Lstat(filepath.Join(root, other))
			require.NoError(t, err)

			assert.False(t, isSeedCacheEntry(file, dir, fs.FileInfoToDirEntry(fileInfo)))
			assert.False(t, isSeedCacheEntry(other, dir, fs.FileInfoToDirEntry(otherInfo)))
		})
		t.Run("キャッシュの名前を持つシンボリックリンクを拒否する", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := "cache/semantic/p" + testArtifactPin
			file := dir + "/" + strings.Repeat("a", 64) + ".json"
			require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o750))
			require.NoError(t, os.Symlink("elsewhere", filepath.Join(root, file)))
			info, err := os.Lstat(filepath.Join(root, file))
			require.NoError(t, err)

			assert.False(t, isSeedCacheEntry(file, dir, fs.FileInfoToDirEntry(info)))
		})
	})
}

func Test_decodeArtifactFile(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("指定したJSONの値を読み込む", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactTestFile(t, dir, metadataArtifactFile, `{"branch":"production"}`)
			var got map[string]string
			require.NoError(t, decodeArtifactFile(testArtifactRoot(t, dir), metadataArtifactFile, &got))
			assert.Equal(t, map[string]string{"branch": "production"}, got)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("存在しないファイルを検査エラーにする", func(t *testing.T) {
			t.Parallel()
			var got map[string]string
			require.ErrorIs(t, decodeArtifactFile(testArtifactRoot(t, t.TempDir()), metadataArtifactFile, &got), errArtifactInvalid)
		})
		t.Run("構文が壊れたJSONを検査エラーにする", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactTestFile(t, dir, metadataArtifactFile, "{")
			var got map[string]string
			require.ErrorIs(t, decodeArtifactFile(testArtifactRoot(t, dir), metadataArtifactFile, &got), errArtifactInvalid)
		})
	})
}

func Test_artifactDestination(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("保存先本体は作らず親ディレクトリを用意する", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "output", "shared")
			got, err := artifactDestination(destination)
			require.NoError(t, err)
			assert.Equal(t, destination, got)
			assert.DirExists(t, filepath.Dir(destination))
			assert.NoDirExists(t, destination)
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("現在ディレクトリを保存先にできない", func(t *testing.T) {
			t.Parallel()
			_, err := artifactDestination(".")
			require.ErrorIs(t, err, errArtifactDestination)
		})
		t.Run("親ディレクトリを作れなければ失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactTestFile(t, dir, "output", "not a directory")
			_, err := artifactDestination(filepath.Join(dir, "output", "shared"))
			require.ErrorContains(t, err, "親ディレクトリを作成")
		})
	})
}

func Test_installArtifactDirectory(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("保存先がまだ存在しなければ成果物一式を置く", func(t *testing.T) {
			t.Parallel()
			parent := t.TempDir()
			staging := filepath.Join(parent, "staging")
			writeArtifactTestFile(t, staging, graphArtifactFile, "graph")
			destination := filepath.Join(parent, "shared")

			require.NoError(t, installArtifactDirectory(staging, destination))
			assert.FileExists(t, filepath.Join(destination, graphArtifactFile))
			assert.NoDirExists(t, staging)
		})
		t.Run("取得済み版を新しい成果物一式に交換する", func(t *testing.T) {
			t.Parallel()
			dir, staging := t.TempDir(), t.TempDir()
			writeArtifactTestFile(t, dir, provenanceArtifactFile, "old")
			writeArtifactTestFile(t, staging, provenanceArtifactFile, "new")
			require.NoError(t, installArtifactDirectory(staging, dir))
			raw, err := testArtifactRoot(t, dir).ReadFile(provenanceArtifactFile)
			require.NoError(t, err)
			assert.Equal(t, "new", string(raw))
		})
		t.Run("空の保存先には成果物一式を置く", func(t *testing.T) {
			t.Parallel()
			destination, staging := t.TempDir(), t.TempDir()
			writeArtifactTestFile(t, staging, graphArtifactFile, "graph")

			require.NoError(t, installArtifactDirectory(staging, destination))
			assert.FileExists(t, filepath.Join(destination, graphArtifactFile))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("取得済みと分からない既存ディレクトリを上書きしない", func(t *testing.T) {
			t.Parallel()
			destination := t.TempDir()
			writeArtifactTestFile(t, destination, "local.txt", "keep")
			require.ErrorIs(t, installArtifactDirectory(t.TempDir(), destination), errArtifactDestination)
			assert.FileExists(t, filepath.Join(destination, "local.txt"))
		})
		t.Run("シンボリックリンクで指定された保存先を交換しない", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			require.NoError(t, os.Symlink(t.TempDir(), destination))
			require.ErrorIs(t, installArtifactDirectory(t.TempDir(), destination), errArtifactDestination)
		})
	})
}

func Test_lockArtifactDestination(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("先行するロックが解放されれば再びロックを取得できる", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			first, err := lockArtifactDestination(destination)
			require.NoError(t, err)
			require.NoError(t, first.Close())

			second, err := lockArtifactDestination(destination)
			require.NoError(t, err)
			require.NoError(t, second.Close())
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("先行するロックが保持されている間は取得できずエラーを返す", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			first, err := lockArtifactDestination(destination)
			require.NoError(t, err)
			t.Cleanup(func() { _ = first.Close() })

			_, err = lockArtifactDestination(destination)
			require.Error(t, err)
		})
		t.Run("ロックの名前がシンボリックリンクなら辿らず失敗する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, os.Symlink("elsewhere", filepath.Join(dir, "shared.lock")))

			_, err := lockArtifactDestination(filepath.Join(dir, "shared"))
			require.ErrorContains(t, err, "ロックを開く")
			assert.NoFileExists(t, filepath.Join(dir, "elsewhere"))
		})
		t.Run("保存先の親が無ければ失敗する", func(t *testing.T) {
			t.Parallel()
			_, err := lockArtifactDestination(filepath.Join(t.TempDir(), "absent", "shared"))
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	})
}

func Test_recoverArtifactDirectory(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("退避先が無ければ何もしない", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")

			require.NoError(t, recoverArtifactDirectory(destination))
			assert.NoDirExists(t, destination)
		})
		t.Run("保存先が無く退避先に出所情報があれば退避先を保存先へ戻す", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			previous := destination + ".previous"
			writeArtifactTestFile(t, previous, provenanceArtifactFile, "old provenance")
			writeArtifactTestFile(t, previous, graphArtifactFile, "old graph")

			require.NoError(t, recoverArtifactDirectory(destination))
			graph, err := testArtifactRoot(t, destination).ReadFile(graphArtifactFile)
			require.NoError(t, err)
			assert.Equal(t, "old graph", string(graph))
			assert.NoDirExists(t, previous)
		})
		t.Run("交換が済んでいれば保存先を残して退避先だけを消す", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			previous := destination + ".previous"
			writeArtifactTestFile(t, previous, provenanceArtifactFile, "old")
			writeArtifactTestFile(t, destination, provenanceArtifactFile, "new")

			require.NoError(t, recoverArtifactDirectory(destination))
			assert.NoDirExists(t, previous)
			raw, err := testArtifactRoot(t, destination).ReadFile(provenanceArtifactFile)
			require.NoError(t, err)
			assert.Equal(t, "new", string(raw))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("退避先に出所情報が無ければ戻さずエラーを返す", func(t *testing.T) {
			t.Parallel()
			destination := filepath.Join(t.TempDir(), "shared")
			previous := destination + ".previous"
			writeArtifactTestFile(t, previous, "unrelated", "keep")

			require.ErrorIs(t, recoverArtifactDirectory(destination), errArtifactDestination)
			assert.FileExists(t, filepath.Join(previous, "unrelated"))
		})
		t.Run("退避先がディレクトリでなければ触らずエラーを返す", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactTestFile(t, dir, "shared.previous", "keep")

			require.ErrorIs(t, recoverArtifactDirectory(filepath.Join(dir, "shared")), errArtifactDestination)
			assert.FileExists(t, filepath.Join(dir, "shared.previous"))
		})
	})
}

func Test_replaceArtifactDirectory(t *testing.T) {
	t.Parallel()
	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("旧版を新しいディレクトリ一式に交換する", func(t *testing.T) {
			t.Parallel()
			dir, staging := t.TempDir(), t.TempDir()
			writeArtifactTestFile(t, dir, "old.json", "old")
			writeArtifactTestFile(t, staging, "new.json", "new")
			require.NoError(t, replaceArtifactDirectory(staging, dir))
			assert.FileExists(t, filepath.Join(dir, "new.json"))
			assert.NoFileExists(t, filepath.Join(dir, "old.json"))
		})
	})
	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("交換用ディレクトリが無い場合は元の内容を復元する", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeArtifactTestFile(t, dir, "old.json", "old")
			err := replaceArtifactDirectory(filepath.Join(t.TempDir(), "missing"), dir)
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.FileExists(t, filepath.Join(dir, "old.json"))
		})
		t.Run("置き換える相手が無ければ新しい成果物を動かさない", func(t *testing.T) {
			t.Parallel()
			staging := t.TempDir()
			require.ErrorIs(t, replaceArtifactDirectory(staging, filepath.Join(t.TempDir(), "absent")), fs.ErrNotExist)
			assert.DirExists(t, staging)
		})
	})
}

func sampleArtifactRun() artifactRun {
	return artifactRun{
		ID: 12, Attempt: 1, Conclusion: "success", Branch: testArtifactBranch, Commit: testArtifactCommit,
		CreatedAt: time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC), Event: "push", Workflow: "graphify-sync.yaml",
	}
}

func withTestArtifactWorkflow(item artifactRun, workflow string) artifactRun {
	item.Workflow = workflow

	return item
}

func artifactJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)

	return string(raw)
}

func writeArtifactFixture(t *testing.T, dir string, item artifactRun, kind string) {
	t.Helper()
	p := shareProvenance{
		Version: 2, Repository: testArtifactRepo, Branch: item.Branch, Workflow: item.Workflow, RunID: item.ID,
		RunAttempt: item.Attempt, SourceCommit: item.Commit, GraphCommit: testArtifactGraph, PromptPin: new(testArtifactPin),
		GraphifyVersion: testArtifactTool, GeneratedAt: testArtifactTime,
	}
	writeArtifactTestFile(t, dir, provenanceArtifactFile, artifactJSON(t, p))
	writeArtifactTestFile(t, dir, graphArtifactFile, `{"built_at_commit":"`+testArtifactGraph+`","nodes":[],"links":[]}`)
	writeArtifactTestFile(t, dir, metadataArtifactFile, `{"schema_version":"1.0.0"}`)
	if kind == seedGraphArtifact {
		writeArtifactTestFile(t, dir, manifestArtifactFile, "{}")
	}
}

func writeArtifactTestFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	filename := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(filename), 0o750))
	require.NoError(t, os.WriteFile(filename, []byte(contents), 0o600))
}

func testArtifactRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })

	return root
}
