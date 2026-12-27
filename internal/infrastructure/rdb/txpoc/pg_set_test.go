package txpoc_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	updateImage = `UPDATE "product_images"`
	insertImage = "product_images ("
)

var errInvalidImages = xerrors.New("image ids must not be nil")

// removeImages は、keep に無い画像を消します。keep が nil か、NULL の要素を含むなら、何も送らずに失敗します。
// GORM Gen の NotIn は nil と空を区別せず全件を消し、NULL が混ざった NOT IN は 1 件も消さないためです。
func removeImages(ctx context.Context, db *gorm.DB, product uuid.UUID, keep []*uuid.UUID) (int64, error) {
	if keep == nil {
		return 0, errInvalidImages
	}
	ids := make([]uuid.UUID, 0, len(keep))
	for _, id := range keep {
		if id == nil {
			return 0, errInvalidImages
		}
		ids = append(ids, *id)
	}
	return deleteImagesExcept(ctx, db, product, ids)
}

// seedImages は、商品 1 の生存画像 i1〜i3 と削除済みの i4、商品 2 の i5 を入れます。
func (e *pgEnv) seedImages(ctx context.Context, t *testing.T) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {product_images} (id, product_id, image_path, display_sort, deleted_at)
SELECT id(i), CASE WHEN i = 5 THEN id(2) ELSE id(1) END, 'i' || i AS image_path, i AS display_sort, CASE WHEN i = 4 THEN timestamptz '2020-01-01' END
FROM generate_series(1, 5) AS i`)
}

// images は、cond に合う画像の行の全体を、番号の順に返します。
func (e *pgEnv) images(ctx context.Context, t *testing.T, cond string) string {
	t.Helper()
	var rows string
	require.NoError(t, e.admin.QueryRow(ctx,
		"SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY p.id), '[]')::text FROM "+e.table("product_images")+" p WHERE "+cond).Scan(&rows))
	return rows
}

func (e *pgEnv) livePaths(ctx context.Context, t *testing.T) []string {
	t.Helper()
	paths := []string{}
	require.NoError(t, e.admin.QueryRow(ctx, "SELECT COALESCE(array_agg(image_path ORDER BY display_sort), '{}') FROM "+
		e.table("product_images")+" WHERE product_id = $1 AND deleted_at IS NULL", fixedID(t, 1).String()).Scan(&paths))
	return paths
}

// checkRemove は、keep の番号の画像だけを残し、ほかの商品の画像・削除済みの画像・残した画像が変わらないことを確かめます。
func checkRemove(id string, keep ...int) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		env.seedImages(ctx, t)
		kept := make([]*uuid.UUID, 0, len(keep))
		unchanged := append(make([]string, 0, 2+len(keep)), "'i4'", "'i5'")
		for _, n := range keep {
			kept = append(kept, new(fixedID(t, n)))
			unchanged = append(unchanged, fmt.Sprintf("'i%d'", n))
		}
		others := "p.image_path IN (" + strings.Join(unchanged, ", ") + ")"
		ref := rowRef{table: "product_images", cond: "p.id = $1", args: []any{fixedID(t, 1).String()}}
		target, err := env.storedRow(ctx, ref)
		require.NoError(t, err)
		before := env.images(ctx, t, others)

		var (
			affected int64
			now      string
		)
		product := fixedID(t, 1)
		res := env.observeRow(t, ref, func(ctx context.Context, db *gorm.DB) error {
			tx, err := ctxTx(ctx)
			if err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, "SELECT now()::text").Scan(&now); err != nil {
				return err
			}
			affected, err = removeImages(ctx, db, product, kept)
			return err
		}, nil)

		assertCommitted(t, target, res)
		assert.Equal(t, tapRows(t, res.window, updateImage), affected)
		recordPg(t, id, pgRecord(formGen, res.window, map[string]any{
			"rowsAffected": affected, "remaining": env.livePaths(ctx, t), "othersUnchanged": before == env.images(ctx, t, others),
		}))
		assert.Equal(t, strconv.FormatInt(affected, 10), env.scalar(ctx, t, "SELECT count(*)::text FROM {product_images} "+
			"WHERE product_id = id(1) AND deleted_at = '"+now+"'::timestamptz AND updated_at = deleted_at"))
	}
}

// scalar は、admin の接続で sql を実行し、1 つの文字列を返します。表と ID の書き方は seedSQL と同じです。
func (e *pgEnv) scalar(ctx context.Context, t *testing.T, sql string) string {
	t.Helper()
	var out string
	require.NoError(t, e.admin.QueryRow(ctx, e.expand(sql)).Scan(&out))
	return out
}

func checkRejectedKeep(id string, keep []*uuid.UUID) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		env.seedImages(ctx, t)
		before := env.images(ctx, t, "true")
		var err error
		w := env.measure(t, func(ctx context.Context, db *gorm.DB) { _, err = removeImages(ctx, db, fixedID(t, 1), keep) })
		require.ErrorIs(t, err, errInvalidImages)
		recordPg(t, id, pgRecord(formNone, w, map[string]any{
			"error": "invalidInput", "statements": w.Statements(), "rowsUnchanged": before == env.images(ctx, t, "true"),
		}))
	}
}

func TestPgPoCImageKeep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("残す画像が空なら、その商品の生存画像をすべて消す", checkRemove("PG-I01/empty"))
		t.Run("残す画像を渡すと、ほかの生存画像だけを消す", checkRemove("PG-I01/partial", 2))
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("nil なら、送る前に失敗する", checkRejectedKeep("PG-I01/nil", nil))
		t.Run("NULL の要素があれば、送る前に失敗する", checkRejectedKeep("PG-I01/null-element", []*uuid.UUID{new(fixedID(t, 2)), nil}))
	})
}

// checkBrokenImages は、画像の一括登録が state で失敗し、既にある行が変わらないことを確かめます。
func checkBrokenImages(id, state string, paths []string, sorts []int16) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
		env.seedImages(ctx, t)
		before := env.images(ctx, t, "true")
		mark := env.tap.Mark()
		err := env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
			_, err := createImages(ctx, db, fixedID(t, 1), []uuid.UUID{fixedID(t, 11), fixedID(t, 12)}, paths, sorts)
			return err
		})
		w := env.tap.Since(mark)
		requireSQLState(t, err, state)
		recordPg(t, id, pgRecord(formRaw, w, map[string]any{
			"sqlState": tapSQLState(w), "rowsUnchanged": before == env.images(ctx, t, "true"),
		}))
	}
}

func TestPgPoCImageCreate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("新しい画像を、渡した順の並びで登録する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			var affected int64
			ref := rowRef{table: "product_images", cond: "true", set: true}
			res := env.observeRow(t, ref, func(ctx context.Context, db *gorm.DB) error {
				var err error
				affected, err = createImages(ctx, db, fixedID(t, 1),
					[]uuid.UUID{fixedID(t, 3), fixedID(t, 1), fixedID(t, 2)}, []string{"a", "b", "c"}, []int16{1, 2, 3})
				return err
			}, nil)
			assertCommitted(t, "", res)
			var sorts []int16
			require.NoError(t, env.admin.QueryRow(ctx, "SELECT array_agg(display_sort ORDER BY image_path) FROM "+
				env.table("product_images")).Scan(&sorts))
			recordPg(t, "PG-I02/new", pgRecord(formRaw, res.window, map[string]any{"rowsAffected": affected, "displaySorts": sorts}))
			assert.Equal(t, tapRows(t, res.window, insertImage), affected)
			assert.Equal(t, "3a1b2c", env.scalar(ctx, t,
				"SELECT string_agg(right(id::text, 1) || image_path, '' ORDER BY image_path) FROM {product_images}"))
		})

		t.Run("既にある ID なら、何も入れず、行も変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedImages(ctx, t)
			before := env.images(ctx, t, "true")
			affected := int64(-1)
			mark := env.tap.Mark()
			require.NoError(t, env.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
				var err error
				affected, err = createImages(ctx, db, fixedID(t, 1), []uuid.UUID{fixedID(t, 2)}, []string{"changed"}, []int16{9})
				return err
			}))
			recordPg(t, "PG-I02/existing-id", pgRecord(formRaw, env.tap.Since(mark), map[string]any{
				"rowsAffected": affected, "rowsUnchanged": before == env.images(ctx, t, "true"),
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("並び順が生存画像と重なれば、1 件も入れずに失敗する",
			checkBrokenImages("PG-I02/duplicate-sort", "23505", []string{"a", "b"}, []int16{9, 3}))
		t.Run("並び順の配列だけが短ければ、NULL になって失敗する",
			checkBrokenImages("PG-I02/short-sorts", "23502", []string{"a", "b"}, []int16{9}))
	})
}

// observeCart は、利用者 1 のカートを番号 9 の ID で作り、返った行と、確定した行を比べて記録します。
func (e *pgEnv) observeCart(t *testing.T, id, before string) *model.Cart {
	t.Helper()
	ctx := context.Background()
	var cart *model.Cart
	ref := rowRef{table: "carts", cond: "p.user_id = $1", args: []any{fixedID(t, 1).String()}}
	res := e.observeRow(t, ref, func(ctx context.Context, db *gorm.DB) error {
		var err error
		cart, err = createOwnerCart(ctx, db, fixedID(t, 9), fixedID(t, 1))
		return err
	}, nil)
	assert.Equal(t, before, res.outside)
	assert.Equal(t, res.inTx, res.afterward)
	returned := "existing"
	if cart.ID == fixedID(t, 9) {
		returned = "new"
	}
	recordPg(t, id, pgRecord(formGenClause, res.window, map[string]any{
		"returnedRow": returned, "cartRows": e.countRows(ctx, t, "carts"),
	}))
	assert.Equal(t, res.afterward, e.scalar(ctx, t, "SELECT to_jsonb(p)::text FROM {carts} p WHERE id = '"+cart.ID.String()+"'"))
	assert.Equal(t, int64(1), tapReturned(t, res.window, `INSERT INTO "carts"`))
	return cart
}

func TestPgPoCCartCreate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("カートが無ければ、作った行を返す", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			assert.False(t, env.observeCart(t, "PG-K01/absent", "").CreatedAt.IsZero())
		})

		t.Run("カートがあれば、その行を変えずに返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			env.seedOwnerCart(ctx, t)
			before := env.scalar(ctx, t, "SELECT to_jsonb(p)::text FROM {carts} p")
			cart := env.observeCart(t, "PG-K01/existing", before)
			assert.Equal(t, before, env.scalar(ctx, t, "SELECT to_jsonb(p)::text FROM {carts} p"))
			assert.Equal(t, 2050, cart.ExpiresAt.UTC().Year())
			assert.Equal(t, 2020, cart.CreatedAt.UTC().Year())
		})

		t.Run("作成した tx の確定まで、別の tx の更新は待つ", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			testkit.HoldSuiteSerialization(t, env.admin)
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			defer cancel()
			env.seedOwnerCart(ctx, t)
			id, owner := fixedID(t, 9), fixedID(t, 1)
			mark := env.tap.Mark()
			first := env.begin(ctx, t, nil, func(ctx context.Context, db *gorm.DB) error {
				_, err := createOwnerCart(ctx, db, id, owner)
				return err
			})
			first.awaitWork(t)
			second := env.begin(ctx, t, nil, func(ctx context.Context, _ *gorm.DB) error {
				return execInTx(ctx, "UPDATE carts SET expires_at = timestamptz '2060-06-01'")
			})
			seen := env.contention(ctx, t, first, second)
			waited := !second.hasWorked()
			require.NoError(t, first.finish(t))
			require.NoError(t, second.finish(t))
			seen["completedAfterCommit"] = waited && second.hasWorked()
			recordPg(t, "PG-K01/blocks-update", pgRecord(formGenClause, env.tap.Since(mark), seen))
			assert.Equal(t, "2060", env.scalar(ctx, t, "SELECT extract(year FROM expires_at)::text FROM {carts}"))
		})
	})
}

func (e *pgEnv) seedOwnerCart(ctx context.Context, t *testing.T) {
	t.Helper()
	e.seedSQL(ctx, t, `INSERT INTO {carts} (id, user_id, expires_at, created_at, updated_at)
VALUES (id(2), id(1), timestamptz '2050-06-01', timestamptz '2020-06-01', timestamptz '2020-06-01')`)
}
