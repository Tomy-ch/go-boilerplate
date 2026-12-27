package txpoc_test

import (
	"cmp"
	"context"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/query"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen/field"
	"gorm.io/gorm"
)

const (
	formGen   = "gen"
	pgOwnerID = "00000000-0000-4000-8000-0000000000ff"
)

const (
	insertProduct = `INSERT INTO "products"`
	selectProduct = `FROM "products"`
)

var errPgRollback = xerrors.New("roll back on purpose")

// rowRef は、1 行を選ぶ表と条件です。条件の中では、表を p と呼びます。
type rowRef struct {
	table, cond string
	args        []any
	// set は、cond に合う行が複数あるときに真にします。値は、行の数と、全部の行の要約です。
	set bool
}

type productUpdate struct {
	affected int64
	version  int32
}

// writeResult は、1 つの tx での書込みを、tx の中・確定の前の外・終わった後の外から見た結果です。
type writeResult struct {
	window                   txpoc.PGWindow
	inTx, outside, afterward string
}

func pgFiles() []string { return []string{"schema.sql", "indexes.sql"} }

func createProduct(ctx context.Context, db *gorm.DB, row *model.Product) error {
	q := query.Use(db)
	return q.Product.WithContext(ctx).Create(row)
}

func takeProduct(ctx context.Context, db *gorm.DB, id uuid.UUID) (*model.Product, error) {
	q := query.Use(db)
	return q.Product.WithContext(ctx).Where(q.Product.ID.Eq(id)).Take()
}

func renameProduct(ctx context.Context, db *gorm.DB, id uuid.UUID, version int32, name string) (productUpdate, error) {
	q := query.Use(db)
	var row model.Product
	res, err := q.Product.WithContext(ctx).Returning(&row, "lock_version").
		Where(q.Product.ID.Eq(id), q.Product.LockVersion.Eq(version)).
		UpdateSimple(q.Product.Name.Value(name), q.Product.LockVersion.Add(1), q.Product.UpdatedAt.SetCol(field.NewTime("", "").Now()))
	return productUpdate{affected: res.RowsAffected, version: row.LockVersion}, err
}

func deleteProduct(ctx context.Context, db *gorm.DB, id uuid.UUID) (int64, error) {
	q := query.Use(db)
	res, err := q.Product.WithContext(ctx).Where(q.Product.ID.Eq(id)).Delete()
	return res.RowsAffected, err
}

func listCategory(ctx context.Context, db *gorm.DB, category uuid.UUID) ([]*model.Product, error) {
	q := query.Use(db)
	return q.Product.WithContext(ctx).Where(q.Product.CategoryID.Eq(category)).Order(q.Product.Name.Asc()).Find()
}

func listLowStock(
	ctx context.Context, db *gorm.DB, category uuid.UUID, below int32, minPrice decimal.Decimal,
) ([]*model.Product, error) {
	q := query.Use(db)
	return q.Product.WithContext(ctx).
		Where(q.Product.CategoryID.Eq(category), q.Product.Quantity.Lt(below), q.Product.Price.Gte(minPrice)).
		Order(q.Product.Name.Asc()).Find()
}

func renameEveryProduct(ctx context.Context, db *gorm.DB, name string) error {
	q := query.Use(db)
	_, err := q.Product.WithContext(ctx).UpdateSimple(q.Product.Name.Value(name))
	return err
}

func deleteEveryProduct(ctx context.Context, db *gorm.DB) error {
	q := query.Use(db)
	_, err := q.Product.WithContext(ctx).Delete()
	return err
}

func renameByForeignColumn(ctx context.Context, db *gorm.DB, cart uuid.UUID, name string) error {
	q := query.Use(db)
	_, err := q.Product.WithContext(ctx).Where(q.CartItem.CartID.Eq(cart)).UpdateSimple(q.Product.Name.Value(name))
	return err
}

func createCopySample(ctx context.Context, db *gorm.DB, id int32, stage string) error {
	q := query.Use(db)
	return q.CopySample.WithContext(ctx).Omit(q.CopySample.BackendPid, q.CopySample.XactID).
		Create(&model.CopySample{ID: id, Stage: stage})
}

func listCopySamples(ctx context.Context, db *gorm.DB, stage string) ([]*model.CopySample, error) {
	q := query.Use(db)
	return q.CopySample.WithContext(ctx).Where(q.CopySample.Stage.Eq(stage)).Order(q.CopySample.ID.Asc()).Find()
}

// createProductAtDBTime は、作成と更新の時刻を送らず、DB の既定値に任せて入れます。
func createProductAtDBTime(ctx context.Context, db *gorm.DB, row *model.Product) error {
	q := query.Use(db)
	return q.Product.WithContext(ctx).Omit(q.Product.CreatedAt, q.Product.UpdatedAt).Create(row)
}

func createSample(ctx context.Context, db *gorm.DB, row *model.TypeSample) error {
	q := query.Use(db)
	return q.TypeSample.WithContext(ctx).Create(row)
}

func createSampleWithoutInteger(ctx context.Context, db *gorm.DB, row *model.TypeSample) error {
	q := query.Use(db)
	return q.TypeSample.WithContext(ctx).Omit(q.TypeSample.DefaultInteger).Create(row)
}

func createSampleWithoutBoolean(ctx context.Context, db *gorm.DB, row *model.TypeSample) error {
	q := query.Use(db)
	return q.TypeSample.WithContext(ctx).Omit(q.TypeSample.DefaultBoolean).Create(row)
}

func createSampleWithoutText(ctx context.Context, db *gorm.DB, row *model.TypeSample) error {
	q := query.Use(db)
	return q.TypeSample.WithContext(ctx).Omit(q.TypeSample.DefaultText).Create(row)
}

func takeSample(ctx context.Context, db *gorm.DB, id uuid.UUID) (*model.TypeSample, error) {
	q := query.Use(db)
	return q.TypeSample.WithContext(ctx).Where(q.TypeSample.ID.Eq(id)).Take()
}

func changeSource(ctx context.Context, db *gorm.DB, id uuid.UUID, source string) error {
	q := query.Use(db)
	_, err := q.TypeSample.WithContext(ctx).Where(q.TypeSample.ID.Eq(id)).UpdateSimple(q.TypeSample.Source.Value(source))
	return err
}

func changeGenerated(ctx context.Context, db *gorm.DB, id uuid.UUID, value string) error {
	q := query.Use(db)
	_, err := q.TypeSample.WithContext(ctx).Where(q.TypeSample.ID.Eq(id)).UpdateSimple(q.TypeSample.SourceUpper.Value(value))
	return err
}

func takeKey(ctx context.Context, db *gorm.DB, scope, key string) (*model.IdempotencyKey, error) {
	q := query.Use(db)
	return q.IdempotencyKey.WithContext(ctx).
		Select(q.IdempotencyKey.Status, q.IdempotencyKey.ResponseStatus, q.IdempotencyKey.ResponsePayload, q.IdempotencyKey.RequestFingerprint).
		Where(q.IdempotencyKey.Scope.Eq(scope), q.IdempotencyKey.IdempotencyKey.Eq(key)).Take()
}

func completeKey(ctx context.Context, db *gorm.DB, scope, key string, status int32, payload []byte) (int64, error) {
	q := query.Use(db)
	res, err := q.IdempotencyKey.WithContext(ctx).
		Where(q.IdempotencyKey.Scope.Eq(scope), q.IdempotencyKey.IdempotencyKey.Eq(key), q.IdempotencyKey.Status.Eq("claimed")).
		UpdateSimple(
			q.IdempotencyKey.Status.Value("completed"), q.IdempotencyKey.ResponseStatus.Value(status),
			q.IdempotencyKey.ResponsePayload.Value(payload), q.IdempotencyKey.CompletedAt.SetCol(field.NewTime("", "").Now()),
		)
	return res.RowsAffected, err
}

func takeSequence(ctx context.Context, db *gorm.DB, stream string) (*model.RealtimeStreamSequence, error) {
	q := query.Use(db)
	return q.RealtimeStreamSequence.WithContext(ctx).Where(q.RealtimeStreamSequence.StreamID.Eq(stream)).Take()
}

// listRecipients は、退会していない利用者の ID を返します。
func listRecipients(ctx context.Context, db *gorm.DB) ([]uuid.UUID, error) {
	q := query.Use(db)
	rows, err := q.User.WithContext(ctx).Select(q.User.ID).Where(q.User.DeletedAt.IsNull()).Find()
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids, err
}

func discontinueProduct(ctx context.Context, db *gorm.DB, id uuid.UUID) (int64, error) {
	q := query.Use(db)
	now := time.Now()
	res, err := q.Product.WithContext(ctx).Where(q.Product.ID.Eq(id)).
		UpdateSimple(q.Product.DiscontinuedAt.Value(now), q.Product.LockVersion.Add(1))
	return res.RowsAffected, err
}

// deleteImagesExcept は、商品の生存している画像のうち、keep に無いものを論理削除し、消した行の数を返します。
// keep が空なら、生存している画像をすべて消します。
func deleteImagesExcept(ctx context.Context, db *gorm.DB, product uuid.UUID, keep []uuid.UUID) (int64, error) {
	q := query.Use(db)
	res, err := q.ProductImage.WithContext(ctx).
		Where(q.ProductImage.ProductID.Eq(product), q.ProductImage.DeletedAt.IsNull(), q.ProductImage.ID.NotIn(keep...)).
		UpdateSimple(
			q.ProductImage.DeletedAt.SetCol(field.NewTime("", "").Now()),
			q.ProductImage.UpdatedAt.SetCol(field.NewTime("", "").Now()),
		)
	return res.RowsAffected, err
}

func newProduct(t *testing.T, n int32, name string) *model.Product {
	t.Helper()
	owner, err := uuid.Parse(pgOwnerID)
	require.NoError(t, err)
	price, err := decimal.Parse("1234.56")
	require.NoError(t, err)
	id, err := uuid.New()
	require.NoError(t, err)
	at := time.Date(2026, time.January, 2, 3, 4, 5, 123456000, time.UTC)
	return &model.Product{
		ID: id, Name: name, Price: price, Quantity: n, StatusID: owner, CategoryID: owner,
		LockVersion: 1, CreatedAt: at, UpdatedAt: at,
	}
}

func (e *pgEnv) table(name string) string { return pgx.Identifier{e.schema, name}.Sanitize() }

// productRow は、測定の外の接続から見た 1 行の中身です。行が無ければ空の文字列を返します。
func (e *pgEnv) productRow(ctx context.Context, id uuid.UUID) (string, error) {
	return e.storedRow(ctx, productRef(id))
}

func productRef(id uuid.UUID) rowRef {
	return rowRef{table: "products", cond: "p.id = $1", args: []any{id.String()}}
}

func (r rowRef) query(e *pgEnv) string {
	from := " FROM " + e.table(r.table) + " p WHERE " + r.cond
	if r.set {
		return "SELECT COALESCE((SELECT count(*) || ':' || md5(string_agg(to_jsonb(p)::text, ',' ORDER BY to_jsonb(p)::text))" + from + "), '')"
	}
	return "SELECT COALESCE((SELECT to_jsonb(p)::text" + from + "), '')"
}

func (e *pgEnv) storedRow(ctx context.Context, ref rowRef) (string, error) {
	var row string
	err := e.admin.QueryRow(ctx, ref.query(e), ref.args...).Scan(&row)
	return row, err
}

func (e *pgEnv) existingRow(ctx context.Context, t *testing.T, id uuid.UUID) string {
	t.Helper()
	row, err := e.productRow(ctx, id)
	require.NoError(t, err)
	require.NotEmpty(t, row)
	return row
}

func (e *pgEnv) seedProducts(ctx context.Context, t *testing.T, rows ...*model.Product) {
	t.Helper()
	db := e.gorm(ctx, t)
	for _, row := range rows {
		require.NoError(t, createProduct(ctx, db, row))
	}
}

func (e *pgEnv) observeWrite(t *testing.T, id uuid.UUID, write func(context.Context, *gorm.DB) error, fail error) writeResult {
	t.Helper()
	return e.observeRow(t, productRef(id), write, fail)
}

// observeRow は、write を 1 つの tx で実行し、ref の行を 3 つの場所から読みます。
// write の後に fail を返し、fail が nil なら確定します。
func (e *pgEnv) observeRow(
	t *testing.T, ref rowRef, write func(context.Context, *gorm.DB) error, fail error,
) writeResult {
	t.Helper()
	ctx := context.Background()
	var res writeResult
	mark := e.tap.Mark()
	err := e.inTx(ctx, func(ctx context.Context, db *gorm.DB) error {
		if err := write(ctx, db); err != nil {
			return err
		}
		tx, err := ctxTx(ctx)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, ref.query(e), ref.args...).Scan(&res.inTx); err != nil {
			return err
		}
		if res.outside, err = e.storedRow(ctx, ref); err != nil {
			return err
		}
		return fail
	})
	if fail == nil {
		require.NoError(t, err)
	} else {
		require.ErrorIs(t, err, fail)
	}
	res.window = e.tap.Since(mark)
	res.afterward, err = e.storedRow(ctx, ref)
	require.NoError(t, err)
	return res
}

// assertCommitted は、tx の中では before から変わって見え、確定の前の外からは before のままで、確定の後は外からも変わって見えることを確かめます。
func assertCommitted(t *testing.T, before string, res writeResult) {
	t.Helper()
	assert.NotEqual(t, before, res.inTx)
	assert.Equal(t, before, res.outside)
	assert.Equal(t, res.inTx, res.afterward)
}

// tapRows は、w の中で part を含む文が変えた行の数です。その文が 1 つでなければ試験を止めます。
func tapRows(t *testing.T, w txpoc.PGWindow, part string) int64 {
	t.Helper()
	affected := tapResult(t, w, part).RowsAffected
	require.NotNil(t, affected)
	return *affected
}

// tapReturned は、w の中で part を含む文が返した行の数です。その文が 1 つでなければ試験を止めます。
func tapReturned(t *testing.T, w txpoc.PGWindow, part string) int64 {
	t.Helper()
	returned := tapResult(t, w, part).RowsReturned
	require.NotNil(t, returned)
	return *returned
}

func tapResult(t *testing.T, w txpoc.PGWindow, part string) pgverify.Event {
	t.Helper()
	var found []pgverify.Event
	for _, e := range w.Events {
		if e.Kind == "result" && strings.Contains(e.SQLShape, part) {
			found = append(found, e)
		}
	}
	require.Len(t, found, 1)
	return found[0]
}

// tapSQLState は、w の中で PostgreSQL が最後に返したエラーの番号です。無ければ空です。
func tapSQLState(w txpoc.PGWindow) string {
	state := ""
	for _, e := range w.Events {
		state = cmp.Or(e.SQLState, state)
	}
	return state
}

func pgRecord(form string, w txpoc.PGWindow, observed map[string]any) pgverify.Record {
	return pgverify.Record{
		Reached: !w.Unsettled, Form: form, Events: w.Events, Observers: []string{pgObserverTap}, Observed: observed,
	}
}

func TestPgPoCCrud(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("作成した 1 行は、確定した後に外から見える", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error { return createProduct(ctx, db, row) }, nil)
			recordPg(t, "PG-A01/create", pgRecord(formGen, res.window, map[string]any{
				"rowsAffected": tapRows(t, res.window, insertProduct), "visibleInTx": res.inTx != "",
				"visibleBeforeCommit": res.outside != "", "visibleAfterEnd": res.afterward == res.inTx && res.afterward != "",
			}))
		})

		t.Run("ID で取った行は、入れた値と一致する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			want := newProduct(t, 1, "p1")
			env.seedProducts(ctx, t, want, newProduct(t, 2, "p2"))
			db := env.gorm(ctx, t)
			mark := env.tap.Mark()
			got, err := takeProduct(ctx, db, want.ID)
			require.NoError(t, err)
			w := env.tap.Since(mark)
			got.CreatedAt, got.UpdatedAt = got.CreatedAt.UTC(), got.UpdatedAt.UTC()
			recordPg(t, "PG-A01/get", pgRecord(formGen, w, map[string]any{
				"rowsReturned": tapReturned(t, w, selectProduct), "valuesMatch": assert.ObjectsAreEqual(want, got),
			}))
		})

		t.Run("version を付けた更新は、新しい version を返し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row, other := newProduct(t, 1, "p1"), newProduct(t, 2, "p2")
			env.seedProducts(ctx, t, row, other)
			before, otherBefore := env.existingRow(ctx, t, row.ID), env.existingRow(ctx, t, other.ID)
			var updated productUpdate
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error {
				var err error
				updated, err = renameProduct(ctx, db, row.ID, 1, "renamed")
				return err
			}, nil)
			otherAfter, err := env.productRow(ctx, other.ID)
			require.NoError(t, err)
			recordPg(t, "PG-A01/update", pgRecord(formGen, res.window, map[string]any{
				"rowsAffected": updated.affected, "returnedVersion": updated.version, "othersUnchanged": otherAfter == otherBefore,
				"visibleInTx": res.inTx != before, "visibleBeforeCommit": res.outside != before,
				"visibleAfterEnd": res.afterward == res.inTx && res.afterward != before,
			}))
			got, err := takeProduct(ctx, env.gorm(ctx, t), row.ID)
			require.NoError(t, err)
			assert.Equal(t, "renamed", got.Name)
			assert.Equal(t, int32(2), got.LockVersion)

			stale, err := renameProduct(ctx, env.gorm(ctx, t), row.ID, 1, "stale")
			require.NoError(t, err)
			assert.Zero(t, stale.affected)
			assert.Equal(t, res.afterward, env.existingRow(ctx, t, row.ID))
		})

		t.Run("削除は 1 行だけを消し、ほかの行を変えない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row, other := newProduct(t, 1, "p1"), newProduct(t, 2, "p2")
			env.seedProducts(ctx, t, row, other)
			before, otherBefore := env.existingRow(ctx, t, row.ID), env.existingRow(ctx, t, other.ID)
			var affected int64
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error {
				var err error
				affected, err = deleteProduct(ctx, db, row.ID)
				return err
			}, nil)
			otherAfter, err := env.productRow(ctx, other.ID)
			require.NoError(t, err)
			recordPg(t, "PG-A01/delete", pgRecord(formGen, res.window, map[string]any{
				"rowsAffected": affected, "othersUnchanged": otherAfter == otherBefore, "visibleInTx": res.inTx == "",
				"visibleBeforeCommit": res.outside != before, "visibleAfterEnd": res.afterward == "",
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Do がエラーで終わると、作成した行は残らない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			res := env.observeWrite(t, row.ID,
				func(ctx context.Context, db *gorm.DB) error { return createProduct(ctx, db, row) }, errPgRollback)
			recordPg(t, "PG-A01/rollback", pgRecord(formGen, res.window, map[string]any{
				"visibleInTx": res.inTx != "", "visibleAfterEnd": res.afterward != "",
			}))
		})
	})
}

func TestPgPoCAddFilter(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("価格の条件を足した一覧は、合う 2 行だけを名前の順に返す", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			names := []string{"p5", "p4", "p3", "p2", "p1"}
			quantities := []int32{3, 3, 3, 3, 100}
			minPrice := decimal.FromInt(1000)
			otherCategory, err := uuid.New()
			require.NoError(t, err)
			nameOf := map[uuid.UUID]string{}
			for i, name := range names {
				row := newProduct(t, quantities[i], name)
				switch name {
				case "p3":
					row.Price = decimal.FromInt(1)
				case "p5":
					row.CategoryID = otherCategory
				}
				env.seedProducts(ctx, t, row)
				nameOf[row.ID] = name
			}
			category, err := uuid.Parse(pgOwnerID)
			require.NoError(t, err)
			db := env.gorm(ctx, t)
			unfiltered, err := listCategory(ctx, db, category)
			require.NoError(t, err)
			require.Len(t, unfiltered, 4)
			mark := env.tap.Mark()
			rows, err := listLowStock(ctx, db, category, 10, minPrice)
			require.NoError(t, err)
			w := env.tap.Since(mark)
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, nameOf[row.ID])
			}
			// 2 つの値は測らずに書く。表の定義が実物と同じことは TestPgPoCSchemaCopy が、生成物がその表のものであることは
			// CI の生成し直しが確かめるので、条件のために列や索引を足せば、そのどちらかが落ちる。
			recordPg(t, "PG-A02/add-filter", pgRecord(formGen, w, map[string]any{
				"ids": ids, "schemaChanged": false, "generatedChanged": false,
			}))
		})
	})
}

func TestPgPoCMissingWhere(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Where の無い更新は、送信の前に止まる", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			w, observed := env.observeRejected(t, func(ctx context.Context, db *gorm.DB) error {
				return renameEveryProduct(ctx, db, "renamed")
			})
			recordPg(t, "PG-N03/update", pgRecord(formGen, w, observed))
		})

		t.Run("Where の無い削除は、送信の前に止まる", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			w, observed := env.observeRejected(t, deleteEveryProduct)
			recordPg(t, "PG-N03/delete", pgRecord(formGen, w, observed))
		})
	})
}

// observeRejected は、送る前に止まるはずの書込みを実行し、そのエラーと、送った文の数と、行が変わらないことを返します。
func (e *pgEnv) observeRejected(
	t *testing.T, write func(context.Context, *gorm.DB) error,
) (txpoc.PGWindow, map[string]any) {
	t.Helper()
	ctx := context.Background()
	row := newProduct(t, 1, "p1")
	e.seedProducts(ctx, t, row)
	before := e.existingRow(ctx, t, row.ID)
	db := e.gorm(ctx, t)
	mark := e.tap.Mark()
	writeErr := write(ctx, db)
	w := e.tap.Since(mark)
	after, err := e.productRow(ctx, row.ID)
	require.NoError(t, err)
	name := "other"
	if xerrors.Is(writeErr, gorm.ErrMissingWhereClause) {
		name = "ErrMissingWhereClause"
	}
	return w, map[string]any{
		"error": name, "statements": w.Statements(), "rowsUnchanged": after == before,
	}
}

func TestPgPoCForeignColumn(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("結合していない表の列を条件にすると、PostgreSQL が拒否する", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			env.seedProducts(ctx, t, row)
			before := env.existingRow(ctx, t, row.ID)
			db := env.gorm(ctx, t)
			mark := env.tap.Mark()
			writeErr := renameByForeignColumn(ctx, db, row.ID, "renamed")
			w := env.tap.Since(mark)
			after, err := env.productRow(ctx, row.ID)
			require.NoError(t, err)
			recordPg(t, "PG-N05/foreign-table", pgRecord(formGen, w, map[string]any{
				"sqlState": tapSQLState(w), "rowsUnchanged": after == before,
			}))
			requireSQLState(t, writeErr, "42P01")
		})
	})
}
