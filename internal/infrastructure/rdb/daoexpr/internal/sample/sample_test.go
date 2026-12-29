package sample

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

func TestRow_TableName(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("列と同じ表の名前を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, "samples", (&Row{}).TableName())
		})
	})
}

func TestCreate(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表は、作ったトランザクションの中にだけある", func(t *testing.T) {
			t.Parallel()

			for range 2 {
				txm.WithinTx(func(ctx context.Context) {
					Create(ctx, t, testDB, Row{ID: 1, Name: "a"})
					assert.Equal(t, []int64{1}, Find(ctx, t, testDB, Name.Eq("a")))
				})
			}
		})
	})
}

func TestFind(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDが0の行も、そのIDで入る", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 0, Name: "a"}, Row{ID: 1, Name: "a"})
				assert.Equal(t, []int64{0, 1}, Find(ctx, t, testDB, Name.Eq("a")))
			})
		})

		t.Run("条件に合う行のIDだけを、小さい順に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 3, Name: "a"}, Row{ID: 2, Name: "b"}, Row{ID: 1, Name: "a"})
				assert.Equal(t, []int64{1, 3}, Find(ctx, t, testDB, Name.Eq("a")))
				assert.Equal(t, []int64{1, 2, 3}, Find(ctx, t, testDB, Ref.IsNull()))
			})
		})
	})
}

func TestRows(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての行を、IDの小さい順に返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				ref, err := uuid.New()
				require.NoError(t, err)
				Create(ctx, t, testDB, Row{ID: 2, Name: "b", Ref: &ref}, Row{ID: 1, Name: "a"})
				assert.Equal(t, []Row{{ID: 1, Name: "a"}, {ID: 2, Name: "b", Ref: &ref}}, Rows(ctx, t, testDB))
			})
		})
	})
}

func TestNext(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("joinが結合した行のIDを、元の行のIDの小さい順に組にする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"}, Row{ID: 2, Name: "b"}, Row{ID: 3, Name: "c"})
				got := Next(ctx, t, testDB, daoexpr.JoinLateral)
				assert.Equal(t, [][2]int64{{1, 2}, {2, 3}}, got)
			})
		})
	})
}

func TestUnite(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("unionが合わせた、両方の条件の行のNameを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"}, Row{ID: 2, Name: "b"}, Row{ID: 3, Name: "c"})
				got := Unite(ctx, t, testDB, daoexpr.Union, Name.Eq("a"), Name.Eq("b"))
				assert.ElementsMatch(t, []string{"a", "b"}, got)
			})
		})
	})
}

func TestWhereSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した条件を、前から順に足す", func(t *testing.T) {
			t.Parallel()

			got, err := WhereSQL("a", "c", clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "b"}}})
			require.NoError(t, err)
			assert.Equal(t, "WHERE a AND b AND c", got)
		})

		t.Run("前の条件が空なら、付けない", func(t *testing.T) {
			t.Parallel()

			got, err := WhereSQL("", "c")
			require.NoError(t, err)
			assert.Equal(t, "WHERE c", got)
		})
	})
}

func TestJoinSQL(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した句ごとに、できたFROMの中身を返す", func(t *testing.T) {
			t.Parallel()

			got := JoinSQL(clause.From{Tables: []clause.Table{{Name: "a"}}}, clause.From{Tables: []clause.Table{{Name: "b"}}})
			assert.Equal(t, []string{`"a"`, `"b"`}, got)
		})
	})
}

func Test_written_WriteQuoted(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表の名前と文字列を、引用符で囲む", func(t *testing.T) {
			t.Parallel()

			var w written
			w.WriteQuoted(clause.Table{Name: "a"})
			w.WriteQuoted("b")
			assert.Equal(t, `"a""b"`, w.String())
		})
	})
}

func Test_written_AddVar(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値の代わりに疑問符を書く", func(t *testing.T) {
			t.Parallel()

			var w written
			w.AddVar(&w, 1)
			assert.Equal(t, "?", w.String())
		})
	})
}

func Test_written_AddError(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡したエラーを返す", func(t *testing.T) {
			t.Parallel()

			var w written
			require.ErrorIs(t, w.AddError(assert.AnError), assert.AnError)
		})
	})
}

func TestPick(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての行から求めた値を読む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"}, Row{ID: 2, Name: "b"})
				var got int64
				require.NoError(t, Pick(ctx, t, testDB, Name.Count(), &got))
				assert.Equal(t, int64(2), got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("読めなければ、エラーを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"})
				var got int64
				require.Error(t, Pick(ctx, t, testDB, Name.Sum(), &got))
			})
		})
	})
}

func TestUpdate(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべての行を更新する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"}, Row{ID: 2, Name: "b"})
				Update(ctx, t, testDB, Name.Value("c"))
				assert.Equal(t, []Row{{ID: 1, Name: "c"}, {ID: 2, Name: "c"}}, Rows(ctx, t, testDB))
			})
		})
	})
}

func TestBind(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表が無くても、文の引数を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, []any{"a"}, Bind(t.Context(), t, testDB, Name.Eq("a")))
		})
	})
}

func Test_where(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見本の表に条件を付け、エラーの無い問い合わせを返す", func(t *testing.T) {
			t.Parallel()

			got := where(t.Context(), t, testDB, Name.Eq("a"))
			require.NoError(t, got.Error)
			assert.Contains(t, got.Statement.Clauses, "WHERE")
		})
	})
}

func Test_do(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("見本の表を、条件を付けて扱う", func(t *testing.T) {
			t.Parallel()

			got := do(t.Context(), t, testDB, Name.Eq("a"))
			assert.Equal(t, tableName, got.TableName())
			assert.Contains(t, got.UnderlyingDB().Statement.Clauses, "WHERE")
		})
	})
}
