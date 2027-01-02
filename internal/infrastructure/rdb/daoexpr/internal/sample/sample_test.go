package sample

import (
	"context"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した関連のパスを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "Children", Path(Children))
		})
	})
}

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

func Test_values(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件に合う行の、渡した列だけを選ぶ", func(t *testing.T) {
			t.Parallel()

			sql, vars, err := Text(values(t.Context(), t, testDB, Name.Eq("a"), Amount).UnderlyingDB())
			require.NoError(t, err)
			assert.Equal(t, `SELECT "samples"."amount" FROM "samples" WHERE "samples"."name" = $1`, sql)
			assert.Equal(t, []any{"a"}, vars)
		})
	})
}

func TestInsert(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した行を登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"})
				require.NoError(t, Insert(ctx, testDB, []Row{{ID: 2, Name: "b"}, {ID: 3, Name: "c"}}))
				assert.Equal(t, []Row{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}, {ID: 3, Name: "c"}}, Rows(ctx, t, testDB))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した句のエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Insert(t.Context(), testDB, []Row{{ID: 1, Name: "a"}}, FailsOnAdd()), ErrClause)
		})
	})
}

func TestInsertColumns(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	seven := int64(7)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した列だけを登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"})
				require.NoError(t, InsertColumns(ctx, testDB, clause.Insert{}, []Row{{ID: 2, Name: "b", Amount: &seven}}, "id", "amount"))
				assert.Equal(t, []Row{{ID: 1, Name: "a"}, {ID: 2, Amount: &seven}}, Rows(ctx, t, testDB))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した句のエラーを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, InsertColumns(t.Context(), testDB, FailsOnAdd(), []Row{{ID: 1}}, "id"), ErrClause)
		})
	})
}

func TestWriteValues(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した列と行を渡し、書いたSQLと引数を返す", func(t *testing.T) {
			t.Parallel()

			write := func(c clause.Clause, b clause.Builder) { c.Expression.Build(b) }
			sql, vars, err := WriteValues(t.Context(), testDB, write, []string{"id", "name"}, [][]any{{1, "a"}})
			require.NoError(t, err)
			assert.Equal(t, `("id","name") VALUES ($1,$2)`, sql)
			assert.Equal(t, []any{1, "a"}, vars)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("書くときのエラーを返す", func(t *testing.T) {
			t.Parallel()

			write := func(_ clause.Clause, b clause.Builder) { failing{}.Build(b) }
			_, _, err := WriteValues(t.Context(), testDB, write, []string{"id"}, [][]any{{1}})
			require.ErrorIs(t, err, ErrClause)
		})
	})
}

func TestInsertFrom(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Amountと、条件に合う行のAmountを選ぶ問い合わせを渡す", func(t *testing.T) {
			t.Parallel()

			var column, sql string
			var vars []any
			from := func(c field.IColumnName, rows interface {
				gen.SubQuery
				UnderlyingDB() *gorm.DB
			},
			) clause.Expression {
				column = c.ColumnName().String()
				var err error
				sql, vars, err = Text(rows.UnderlyingDB())
				require.NoError(t, err)
				return FailsOnAdd()
			}
			require.ErrorIs(t, InsertFrom(t.Context(), t, testDB, from, Name.Eq("a"), Row{ID: 1}), ErrClause)
			assert.Equal(t, "amount", column)
			assert.Contains(t, sql, `SELECT "samples"."amount" FROM`)
			assert.Equal(t, []any{"a"}, vars)
		})
	})
}

func TestNamed(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Nameの条件を1つ持つ句を返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, clause.Where{Exprs: []clause.Expression{Name.Eq("a")}}, Named("a"))
		})
	})
}

func TestRead(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("句を付けただけで、文にはしない", func(t *testing.T) {
			t.Parallel()

			read := Read(t.Context(), testDB, Named("a"))
			require.NoError(t, read.Error)
			assert.Contains(t, read.Statement.Clauses, "WHERE")
			assert.Empty(t, read.Statement.SQL.String())
		})
	})
}

func TestIDs(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを送り、行のIDを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				Create(ctx, t, testDB, Row{ID: 1, Name: "a"}, Row{ID: 2, Name: "b"})
				got, err := IDs(Read(ctx, testDB, Named("b")))
				require.NoError(t, err)
				assert.Equal(t, []int64{2}, got)
			})
		})
	})
}

func TestBuilt(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせを文にする", func(t *testing.T) {
			t.Parallel()

			built := Built(Read(t.Context(), testDB, Named("a")))
			require.NoError(t, built.Error)
			assert.NotEmpty(t, built.Statement.SQL.String())
		})
	})
}

func TestText(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("渡した句を前から順に付けた、SQLと引数を返す", func(t *testing.T) {
			t.Parallel()

			sql, vars, err := Text(Read(t.Context(), testDB, Named("a"), Named("b")))
			require.NoError(t, err)
			assert.Contains(t, sql, ` WHERE "samples"."name" = $1 AND "samples"."name" = $2`)
			assert.Equal(t, []any{"a", "b"}, vars)
		})
	})
}

func TestFailsOnAdd(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("問い合わせに付けた時点でエラーになる", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, Read(t.Context(), testDB, FailsOnAdd()).Error, ErrClause)
		})
	})
}

func TestFailsOnBuild(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("付けた時点ではエラーにならず、文にするとエラーになる", func(t *testing.T) {
			t.Parallel()

			read := Read(t.Context(), testDB, FailsOnBuild())
			require.NoError(t, read.Error)
			require.ErrorIs(t, Built(read).Error, ErrClause)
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

func Test_failing_ModifyStatement(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("onAddでなければ、エラーを足さない", func(t *testing.T) {
			t.Parallel()

			s := &gorm.Statement{DB: &gorm.DB{Config: &gorm.Config{}}}
			failing{}.ModifyStatement(s)
			require.NoError(t, s.Error)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("onAddなら、エラーを足す", func(t *testing.T) {
			t.Parallel()

			s := &gorm.Statement{DB: &gorm.DB{Config: &gorm.Config{}}}
			failing{onAdd: true}.ModifyStatement(s)
			require.ErrorIs(t, s.Error, ErrClause)
		})
	})
}

func Test_failing_Build(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーを足す", func(t *testing.T) {
			t.Parallel()

			s := &gorm.Statement{DB: &gorm.DB{Config: &gorm.Config{}}}
			failing{}.Build(s)
			require.ErrorIs(t, s.Error, ErrClause)
		})
	})
}
