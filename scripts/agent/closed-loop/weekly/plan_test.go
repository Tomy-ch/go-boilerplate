package weekly

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/issue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testURL = "https://github.com/example/feedback"

var errNoID = xerrors.New("no entropy")

func Test_newPlan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関心ごとの統合先と、重ならない元Issueを、別々の印で未着手にする", func(t *testing.T) {
			t.Parallel()

			p, err := newPlan(testURL, []Concern{about("A", 1, 2, 1), about("B", 2, 3)}, uuid.New)

			require.NoError(t, err)
			assert.Equal(t, planVersion, p.Version)
			assert.Equal(t, testURL, p.Repository)
			require.Len(t, p.Destinations, 2)
			assert.Equal(t, about("A", 1, 2), p.Destinations[0].Concern)
			assert.Equal(t, progress{Stage: stagePending}, p.Destinations[0].Progress)
			require.Len(t, p.Sources, 3)
			assert.Equal(t, []int{1, 2, 3}, []int{p.Sources[0].Issue, p.Sources[1].Issue, p.Sources[2].Issue})
			assert.Equal(t, stagePending, p.Sources[0].Stage)
			assert.Len(t, map[string]bool{
				p.Destinations[0].Marker: true, p.Destinations[1].Marker: true,
				p.Sources[0].Marker: true, p.Sources[1].Marker: true, p.Sources[2].Marker: true,
			}, 5)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("統合先の印を作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newPlan(testURL, []Concern{about("A", 1)}, failingAfter(0))

			require.ErrorIs(t, err, errNoID)
		})

		t.Run("元Issueの印を作れなければ失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := newPlan(testURL, []Concern{about("A", 1)}, failingAfter(1))

			require.ErrorIs(t, err, errNoID)
		})

		t.Run("形式に合わない関心は計画にしない", func(t *testing.T) {
			t.Parallel()

			_, err := newPlan(testURL, []Concern{about("", 1)}, uuid.New)

			require.ErrorIs(t, err, errPlanShape)
		})
	})
}

func Test_loadPlan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保存した計画をそのまま読み返す", func(t *testing.T) {
			t.Parallel()

			dir, p := t.TempDir(), testPlan(t, about("<A> & B", 1))
			require.NoError(t, p.save(dir))

			got, err := loadPlan(dir, testURL)

			require.NoError(t, err)
			assert.Equal(t, p, got)
		})

		t.Run("計画が無ければnilを返す", func(t *testing.T) {
			t.Parallel()

			got, err := loadPlan(t.TempDir(), testURL)

			require.NoError(t, err)
			assert.Nil(t, got)
		})

		t.Run("分類を持たない版の計画は、分類を空として読む", func(t *testing.T) {
			t.Parallel()

			got, err := loadPlan(writePlan(t, `{"title":"A","body":"","sources":[1]}`), testURL)

			require.NoError(t, err)
			assert.Equal(t, Concern{Title: "A", Sources: []int{1}, Kinds: []issue.Kind{}}, got.Destinations[0].Concern)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("別のリポジトリの計画は使わない", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, testPlan(t, about("A", 1)).save(dir))

			_, err := loadPlan(dir, "https://github.com/example/other")

			require.ErrorIs(t, err, errPlanRepository)
		})

		t.Run("壊れたJSONは、計画が無いことにせず失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, planFile), []byte("{"), 0o600))

			_, err := loadPlan(dir, testURL)

			require.ErrorIs(t, err, errPlanShape)
		})

		t.Run("形式の合わない計画は失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, planFile), []byte("{}"), 0o600))

			_, err := loadPlan(dir, testURL)

			require.ErrorIs(t, err, errPlanShape)
		})

		t.Run("ファイルを読めなければ失敗する", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(dir, planFile), 0o750))

			_, err := loadPlan(dir, testURL)

			require.ErrorContains(t, err, "統合計画を読めません")
		})

		t.Run("説明の欄が無い計画は、空の説明とみなさずに失敗する", func(t *testing.T) {
			t.Parallel()

			_, err := loadPlan(writePlan(t, `{"title":"A","sources":[1],"kinds":["skill"]}`), testURL)

			require.ErrorIs(t, err, errPlanShape)
		})
	})
}

// writePlan は、concern の JSON だけを持つ、まだ何も書き込んでいない計画を置いたディレクトリを返します。
func writePlan(t *testing.T, concern string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, planFile), []byte(`{"version":1,"repository":"`+testURL+`",
"destinations":[{"concern":`+concern+`,"marker":"0b0f6a0e-2f3c-4d5e-8a9b-0c1d2e3f4a5b","progress":{"stage":"pending"}}],
"sources":[{"issue":1,"marker":"1b0f6a0e-2f3c-4d5e-8a9b-0c1d2e3f4a5b","stage":"pending"}]}`), 0o600))

	return dir
}

func Test_hasBodies(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての関心に欄があれば、空でもあるとする", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasBodies([]byte(`{"destinations":[{"concern":{"body":""}},{"concern":{"body":"b"}}]}`)))
		})

		t.Run("1つでも欄が無いかnullなら、無いとする", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasBodies([]byte(`{"destinations":[{"concern":{"body":"b"}},{"concern":{}}]}`)))
			assert.False(t, hasBodies([]byte(`{"destinations":[{"concern":{"body":null}}]}`)))
		})

		t.Run("読めないJSONなら、無いとする", func(t *testing.T) {
			t.Parallel()
			assert.False(t, hasBodies([]byte(`{`)))
		})
	})
}

func Test_plan_save(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本人だけが読めるファイルに、記号を変えずに書く", func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			require.NoError(t, testPlan(t, about("<A> & B", 1)).save(dir))

			content, err := os.ReadFile(filepath.Join(dir, planFile)) //nolint:gosec // テスト内で組み立てた一時パス
			require.NoError(t, err)
			assert.Contains(t, string(content), `"title": "<A> & B"`)
			info, err := os.Stat(filepath.Join(dir, planFile))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(privateFile), info.Mode().Perm())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書けなければ、保存の失敗と分かるように返す", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, testPlan(t, about("A", 1)).save(filepath.Join(t.TempDir(), "none")), errPlanWrite)
		})
	})
}

func Test_plan_validate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作った計画と、作成済みの計画を通す", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			require.NoError(t, p.validate())

			p.Destinations[0].Progress = progress{Stage: stageCreated, Issue: 900}
			require.NoError(t, p.validate())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("版が違えば拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Version = 2

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("リポジトリが無ければ拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Repository = ""

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("統合先が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Destinations = nil

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("統合先がnullなら拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Destinations[0] = nil

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("統合先の形が崩れていれば拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Destinations[0].Marker = "x"

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("元Issueがnullなら拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Sources[0] = nil

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("元Issueの印が崩れていれば拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Sources[0].Marker = "x"

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("元Issueの進み具合を知らなければ拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Sources[0].Stage = stageCreated

			require.ErrorIs(t, p.validate(), errPlanShape)
		})

		t.Run("関心の根拠と元Issueの一覧が違えば拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Sources[0].Issue = 2

			require.ErrorIs(t, p.validate(), errPlanSources)
		})

		t.Run("元Issueが重なっていれば拒む", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1))
			p.Sources = append(p.Sources, p.Sources[0])

			require.ErrorIs(t, p.validate(), errPlanSources)
		})
	})
}

func Test_plan_referenced(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関心の順に、重ねずに返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{2, 1, 3}, testPlan(t, about("A", 2, 1), about("B", 1, 3)).referenced())
		})
	})
}

func Test_plan_complete(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべて作成済みで、すべて閉じていれば終わったとみなす", func(t *testing.T) {
			t.Parallel()
			assert.True(t, finished(testPlan(t, about("A", 1))).complete())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("統合先が残っていれば終わっていない", func(t *testing.T) {
			t.Parallel()

			p := finished(testPlan(t, about("A", 1), about("B", 1)))
			p.Destinations[1].Progress = progress{Stage: stageCreating}

			assert.False(t, p.complete())
		})

		t.Run("元Issueが残っていれば終わっていない", func(t *testing.T) {
			t.Parallel()

			p := finished(testPlan(t, about("A", 1, 2)))
			p.Sources[1].Stage = stageClosing

			assert.False(t, p.complete())
		})
	})
}

func Test_plan_destinationsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("元Issueを根拠にした統合先だけを返す", func(t *testing.T) {
			t.Parallel()

			numbers, ready := finished(testPlan(t, about("A", 1), about("B", 2), about("C", 1))).destinationsOf(1)

			assert.True(t, ready)
			assert.Equal(t, []int{900, 902}, numbers)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作れていない統合先があれば偽を返す", func(t *testing.T) {
			t.Parallel()

			p := finished(testPlan(t, about("A", 1), about("B", 1)))
			p.Destinations[1].Progress = progress{Stage: stageCreating}

			_, ready := p.destinationsOf(1)

			assert.False(t, ready)
		})
	})
}

func Test_plan_status(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未作成、作成結果が未確定、作成済みを分け、確定していないものには印を添える", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("A", 1), about("B", 2), about("C", 1, 2))
			p.Destinations[1].Progress = progress{Stage: stageCreating}
			p.Destinations[2].Progress = progress{Stage: stageCreated, Issue: 902}

			assert.Equal(t, []string{
				"  統合先 1: 未作成 A (元 Issue #1)",
				"  統合先 2: 作成結果未確定 " + markerLine(p.Destinations[1].Marker) + " B (元 Issue #2)",
				"  統合先 3: 作成済み #902 C (元 Issue #1 #2)",
				"  元 Issue #1: 統合先待ち",
				"  元 Issue #2: 統合先待ち",
			}, p.status())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できない題は、中身を出さない", func(t *testing.T) {
			t.Parallel()

			got := testPlan(t, about("pwd: hunter2secret", 1)).status()

			assert.Equal(t, "  統合先 1: 未作成 (題は公開できないので省略) (元 Issue #1)", got[0])
		})
	})
}

func Test_plan_publishable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未作成の文だけを直し、作成を送ったものは変えない", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("@a", 1), about("@b", 2), about("pwd: hunter2secret", 3))
			p.Destinations[1].Progress = progress{Stage: stageCreating}
			p.Destinations[2].Progress = progress{Stage: stageCreated, Issue: 900}

			require.NoError(t, p.publishable())
			assert.Equal(t, "＠a", p.Destinations[0].Concern.Title)
			assert.Equal(t, "＠a の説明", p.Destinations[0].Concern.Body)
			assert.Equal(t, "@b", p.Destinations[1].Concern.Title)
			assert.Equal(t, "pwd: hunter2secret", p.Destinations[2].Concern.Title)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できない統合先をすべて示し、どれも変えない", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, about("@a", 1), about("pwd: hunter2secret", 2), Concern{Title: "C", Sources: []int{3}})

			err := p.publishable()

			require.ErrorIs(t, err, errUnpublishable)
			require.ErrorContains(t, err, "統合先 2 (元 Issue #2) 題: 秘密に見える、説明: 秘密に見える / 統合先 3 (元 Issue #3) 説明: 空")
			assert.Equal(t, "@a", p.Destinations[0].Concern.Title)
		})
	})
}

func Test_plan_sourceState(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("統合先が揃ったかどうかと、進み具合を示す", func(t *testing.T) {
			t.Parallel()

			p := finished(testPlan(t, about("A", 1)))
			state := func(s stage) string { return p.sourceState(&planSource{Issue: 1, Marker: "m", Stage: s}) }

			assert.Equal(t, "参照コメント待ち", state(stagePending))
			assert.Equal(t, "参照コメントの結果未確定 "+markerLine("m"), state(stageCommenting))
			assert.Equal(t, "クローズ待ち", state(stageCommented))
			assert.Equal(t, "クローズ結果未確定", state(stageClosing))
			assert.Equal(t, "クローズ済み", state(stageClosed))
			p.Destinations[0].Progress = progress{Stage: stagePending}
			assert.Equal(t, "統合先待ち", state(stagePending))
		})
	})
}

func Test_planDestination_title(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できる形に直した題を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "＠someone の手順", (&planDestination{Concern: about("@someone の手順", 1)}).title())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("公開できない題は、中身を出さない", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "(題は公開できないので省略)", (&planDestination{Concern: about("pwd: hunter2secret", 1)}).title())
		})
	})
}

func Test_planDestination_valid(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類の無い関心も通す", func(t *testing.T) {
			t.Parallel()

			p := testPlan(t, Concern{Title: "A", Sources: []int{1}})

			assert.True(t, p.Destinations[0].valid())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("件名が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Concern.Title = ""

			assert.False(t, d.valid())
		})

		t.Run("根拠が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Concern.Sources = nil

			assert.False(t, d.valid())
		})

		t.Run("根拠の番号が正でなければ拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Concern.Sources = []int{1, 0}

			assert.False(t, d.valid())
		})

		t.Run("知らない分類があれば拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Concern.Kinds = []issue.Kind{"x"}

			assert.False(t, d.valid())
		})

		t.Run("印が崩れていれば拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Marker = ""

			assert.False(t, d.valid())
		})

		t.Run("進み具合を知らなければ拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Progress.Stage = stageClosed

			assert.False(t, d.valid())
		})

		t.Run("作成済みなのに番号が無ければ拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Progress.Stage = stageCreated

			assert.False(t, d.valid())
		})

		t.Run("作成済みでないのに番号があれば拒む", func(t *testing.T) {
			t.Parallel()

			d := testPlan(t, about("A", 1)).Destinations[0]
			d.Progress.Issue = 900

			assert.False(t, d.valid())
		})
	})
}

func Test_validMarker(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDを通す", func(t *testing.T) {
			t.Parallel()
			assert.True(t, validMarker("123e4567-e89b-42d3-a456-426614174000"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDでなければ拒む", func(t *testing.T) {
			t.Parallel()
			assert.False(t, validMarker("x --> 本文"))
		})
	})
}

func Test_markerLine(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("本文に見えないコメントにする", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "<!-- closed-loop-consolidation:m -->", markerLine("m"))
		})
	})
}

func Test_unique(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("最初に出た順を保って重なりを除く", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []int{3, 1, 2}, unique([]int{3, 1, 3, 2, 1}))
		})
	})
}

func about(title string, sources ...int) Concern {
	return Concern{Title: title, Body: strings.TrimSpace(title + " の説明"), Sources: sources, Kinds: []issue.Kind{issue.KindSkill}}
}

func testPlan(t *testing.T, concerns ...Concern) *plan {
	t.Helper()

	p, err := newPlan(testURL, concerns, uuid.New)
	require.NoError(t, err)

	return p
}

// finished は、統合先を 900 から順に作り終え、元 Issue をすべて閉じた計画にします。
func finished(p *plan) *plan {
	for i, d := range p.Destinations {
		d.Progress = progress{Stage: stageCreated, Issue: 900 + i}
	}

	for _, s := range p.Sources {
		s.Stage = stageClosed
	}

	return p
}

// failingAfter は、n 個の印を作った後に失敗します。
func failingAfter(n int) func() (uuid.UUID, error) {
	return func() (uuid.UUID, error) {
		if n == 0 {
			return uuid.UUID{}, errNoID
		}

		n--

		return uuid.New()
	}
}
