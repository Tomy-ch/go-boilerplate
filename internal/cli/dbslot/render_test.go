package dbslot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolver_PrintEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make が eval できる KEY=VALUE を出力する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "DB_LOCAL='wt3_local'\n")
			assert.Contains(t, out.String(), "DB_TEST='wt3_test'\n")
			assert.Contains(t, out.String(), "SCHEMA_GEN_DB='gen_schema_wt3'\n")
			assert.Contains(t, out.String(), "APP_PROJECT='gobp-wt-3'\n")
			assert.Contains(t, out.String(), "AUTH_ISSUER='http://localhost:2013/default'\n")
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE='--no-recreate'\n")
			assert.Contains(t, out.String(), "GOBP_GIT_CONTEXT='linked-worktree'\n")
		})

		t.Run("リースを回収されていれば生成用データベースを空で出力する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, nil }})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "SCHEMA_GEN_DB=''\n")
		})

		t.Run("単一 checkout では --no-recreate を渡さない", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.PrintEnv(t.Context()))
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE=''\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定不能なら何も出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.PrintEnv(t.Context()), errGitLayoutUnreadable)
			assert.Empty(t, out.String())
		})

		t.Run("リースを確認できなければ、主 checkout の資源名を出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolverWithLease(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"},
				&LeaseProbe{OwnedBySelf: func(int) (bool, error) { return false, errBoom }})

			require.ErrorIs(t, r.PrintEnv(t.Context()), errBoom)
			assert.Empty(t, out.String())
		})
	})
}

func TestResolver_PrintValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("どのデータベースとプロジェクトを叩くのかを表示する", func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			writeSlot(t, root, slotFileContent)
			r, out := newResolver(t, root, probeStub{dirs: "/repo/.git/worktrees/wt3\n/repo/.git\n"})

			require.NoError(t, r.PrintValues(t.Context()))
			assert.Contains(t, out.String(), "git context       : linked-worktree")
			assert.Contains(t, out.String(), "slot held         : yes")
			assert.Contains(t, out.String(), "DB_LOCAL          : wt3_local")
			assert.Contains(t, out.String(), "APP_PROJECT       : gobp-wt-3")
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE : --no-recreate")
		})

		t.Run("渡さない値は空欄にせず明示する", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirs: ".git\n.git\n"})

			require.NoError(t, r.PrintValues(t.Context()))
			assert.Contains(t, out.String(), "INFRA_NO_RECREATE : （起動のときに、ほかの checkout が使用中かを見て決めます）")
			assert.Contains(t, out.String(), "slot held         : no")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("判定不能なら何も出力せず失敗させる", func(t *testing.T) {
			t.Parallel()

			r, out := newResolver(t, t.TempDir(), probeStub{dirsErr: errGitFailed, hasGitEntry: true})

			require.ErrorIs(t, r.PrintValues(t.Context()), errGitLayoutUnreadable)
			assert.Empty(t, out.String())
		})
	})
}

func TestRenderEnv(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("make が eval できる KEY='VALUE' を 1 行 1 変数で並べる", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{
				Git:                 GitLinkedWorktree,
				DBLocal:             "wt3_local",
				DBTest:              "wt3_test",
				SchemaGenDB:         "gen_schema_wt3",
				AppProject:          "gobp-wt-3",
				AuthIssuer:          "http://localhost:2013/default",
				InfraNoRecreate:     noRecreateFlag,
				RealtimeTableSuffix: "local_wt3",
				RealtimeQueuePrefix: "realtime-local-wt3",
				RealtimeTopic:       "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3",
			})

			assert.Equal(t, "GOBP_GIT_CONTEXT='linked-worktree'\n"+
				"DB_LOCAL='wt3_local'\n"+
				"DB_TEST='wt3_test'\n"+
				"SCHEMA_GEN_DB='gen_schema_wt3'\n"+
				"APP_PROJECT='gobp-wt-3'\n"+
				"AUTH_ISSUER='http://localhost:2013/default'\n"+
				"INFRA_NO_RECREATE='--no-recreate'\n"+
				"REALTIME_TABLE_SUFFIX='local_wt3'\n"+
				"REALTIME_QUEUE_PREFIX='realtime-local-wt3'\n"+
				"REALTIME_TOPIC='arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3'\n", got)
		})

		t.Run("空の値もキーごと出力し、変数の欠落にしない", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{Git: GitMainCheckout})

			assert.Contains(t, got, "INFRA_NO_RECREATE=''\n")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値に含まれる単引用符をエスケープし、eval を壊させない", func(t *testing.T) {
			t.Parallel()

			got := RenderEnv(Values{DBLocal: "it's"})

			assert.Contains(t, got, `DB_LOCAL='it'\''s'`)
		})
	})
}

func TestRenderValues(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("解決済みの値を項目ごとに並べる", func(t *testing.T) {
			t.Parallel()

			got := RenderValues(Values{
				Git:                 GitLinkedWorktree,
				SlotHeld:            true,
				DBLocal:             "wt3_local",
				DBTest:              "wt3_test",
				SchemaGenDB:         "gen_schema_wt3",
				AppProject:          "gobp-wt-3",
				AuthIssuer:          "http://localhost:2013/default",
				InfraNoRecreate:     noRecreateFlag,
				RealtimeTableSuffix: "local_wt3",
				RealtimeQueuePrefix: "realtime-local-wt3",
				RealtimeTopic:       "arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3",
			})

			assert.Equal(t, "\n--- この checkout の解決済みの値 ---\n"+
				"git context       : linked-worktree\n"+
				"slot held         : yes\n"+
				"DB_LOCAL          : wt3_local\n"+
				"DB_TEST           : wt3_test\n"+
				"SCHEMA_GEN_DB     : gen_schema_wt3\n"+
				"APP_PROJECT       : gobp-wt-3\n"+
				"AUTH_ISSUER       : http://localhost:2013/default\n"+
				"INFRA_NO_RECREATE : --no-recreate\n"+
				"REALTIME_TABLE    : local_wt3\n"+
				"REALTIME_QUEUE    : realtime-local-wt3\n"+
				"REALTIME_TOPIC    : arn:aws:sns:us-east-1:000000000000:realtime-fanout-local-wt3\n", got)
		})

		t.Run("渡さないフラグは空欄ではなく明示の文言で示す", func(t *testing.T) {
			t.Parallel()

			got := RenderValues(Values{Git: GitMainCheckout})

			assert.Equal(t, "\n--- この checkout の解決済みの値 ---\n"+
				"git context       : main-checkout\n"+
				"slot held         : no\n"+
				"DB_LOCAL          : （なし）\n"+
				"DB_TEST           : （なし）\n"+
				"SCHEMA_GEN_DB     : （なし）\n"+
				"APP_PROJECT       : （なし）\n"+
				"AUTH_ISSUER       : \n"+
				"INFRA_NO_RECREATE : （起動のときに、ほかの checkout が使用中かを見て決めます）\n"+
				"REALTIME_TABLE    : （なし）\n"+
				"REALTIME_QUEUE    : （なし）\n"+
				"REALTIME_TOPIC    : （なし）\n", got)
		})
	})
}

func Test_orDefault(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値があればその値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "wt3_local", orDefault("wt3_local", defaultDBLocal))
		})

		t.Run("空なら既定値を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, defaultDBLocal, orDefault("", defaultDBLocal))
		})
	})
}

func Test_yesNo(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("真は yes を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "yes", yesNo(true))
		})

		t.Run("偽は no を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "no", yesNo(false))
		})
	})
}
