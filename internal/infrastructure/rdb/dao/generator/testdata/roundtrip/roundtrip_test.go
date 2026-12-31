//go:build dao_generator_roundtrip

package roundtrip

import (
	"context"
	_ "embed"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/generator/testdata/roundtrip/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/generator/testdata/roundtrip/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/logging"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	"go-boilerplate/internal/usecase/boundary/tx"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const caseDeadline = 30 * time.Second

//go:embed schema.sql
var schemaSQL string

type samples struct {
	db   driver.DatabaseDriver
	sent func() []map[string]any
}

type statement struct {
	sql  string
	args int64
}

type insert struct {
	values map[string]string
	args   int64
}

func newSchema(t *testing.T) testkit.IsolatedSchema {
	t.Helper()
	schema := testkit.NewIsolatedSchema(t)
	_, err := openSamples(t, schema).db.Exec(caseContext(t), schemaSQL)
	require.NoError(t, err)
	return schema
}

func openSamples(t *testing.T, schema testkit.IsolatedSchema) samples {
	t.Helper()
	logger, observed := logging.NewObservedTestLogger(t)
	db := schema.Open(t, logger, func(testkit.StatementRecord) {}, func(in *config.Loader) {
		in.Database.SlowQueryWarnThreshold = 0
		in.DBConnection.MaxConns = 1
		in.DBConnection.MinConns = 0
	})
	return samples{db: db, sent: func() []map[string]any {
		var fields []map[string]any
		for _, entry := range observed.FilterMessage("DB query completed").All() {
			fields = append(fields, entry.ContextMap())
		}
		return fields
	}}
}

func caseContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), caseDeadline)
	t.Cleanup(cancel)
	return ctx
}

func (s samples) query(ctx context.Context) *query.Query { return query.Use(driver.Gorm(ctx, s.db)) }

func TestReservedAssociationNames(t *testing.T) {
	t.Parallel()

	s := openSamples(t, newSchema(t))
	ctx := caseContext(t)
	_, err := s.db.Exec(ctx, `INSERT INTO accounts (id) VALUES (10), (20), (30), (40);
INSERT INTO transfers (id, owner_id, table_id, table_name_id, with_context_id) VALUES (50, 10, 20, 30, 40)`)
	require.NoError(t, err)

	q := s.query(ctx).Transfer
	row, err := q.WithContext(ctx).
		Joins(q.TableByTableID, q.TableNameByTableNameID, q.WithContextByWithContextID).Where(q.ID.Eq(50)).Take()
	require.NoError(t, err)
	require.NotNil(t, row.TableByTableID)
	require.NotNil(t, row.TableNameByTableNameID)
	require.NotNil(t, row.WithContextByWithContextID)
	assert.Equal(t, int64(20), row.TableByTableID.ID)
	assert.Equal(t, int64(30), row.TableNameByTableNameID.ID)
	assert.Equal(t, int64(40), row.WithContextByWithContextID.ID)
}

func TestAssociationQueryTypeNames(t *testing.T) {
	t.Parallel()

	s := openSamples(t, newSchema(t))
	ctx := caseContext(t)
	_, err := s.db.Exec(ctx, `INSERT INTO accounts (id) VALUES (10), (20), (30);
INSERT INTO transfers (id, owner_id, approver_id, approver_tx_id) VALUES (40, 10, 20, 30)`)
	require.NoError(t, err)

	q := s.query(ctx).Transfer
	row, err := q.WithContext(ctx).
		Preload(q.ApproverByApproverID, q.ApproverTxByApproverTxID).Where(q.ID.Eq(40)).Take()
	require.NoError(t, err)
	require.NotNil(t, row.ApproverByApproverID)
	require.NotNil(t, row.ApproverTxByApproverTxID)
	assert.Equal(t, int64(20), row.ApproverByApproverID.ID)
	assert.Equal(t, int64(30), row.ApproverTxByApproverTxID.ID)
}

func TestBelongsToDirection(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		s := openSamples(t, newSchema(t))
		_, err := s.db.Exec(caseContext(t), `INSERT INTO accounts (id, owner_id) VALUES (10, NULL), (20, 30);
INSERT INTO transfers (id, owner_id) VALUES (30, 10)`)
		require.NoError(t, err)

		t.Run("同名の列が両方にあっても結合で外部キーの参照先を取得する", func(t *testing.T) {
			t.Parallel()
			ctx := caseContext(t)
			q := s.query(ctx).Transfer
			row, err := q.WithContext(ctx).Joins(q.Owner).Where(q.ID.Eq(30)).Take()
			require.NoError(t, err)
			require.NotNil(t, row.Owner)
			assert.Equal(t, int64(10), row.Owner.ID)
		})

		t.Run("同名の列が両方にあっても関連の先読みで外部キーの参照先を取得する", func(t *testing.T) {
			t.Parallel()
			ctx := caseContext(t)
			q := s.query(ctx).Transfer
			row, err := q.WithContext(ctx).Preload(q.Owner).Where(q.ID.Eq(30)).Take()
			require.NoError(t, err)
			require.NotNil(t, row.Owner)
			assert.Equal(t, int64(10), row.Owner.ID)
		})
	})
}

func TestAssociationColumnAliasCollision(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		s := openSamples(t, newSchema(t))
		_, err := s.db.Exec(caseContext(t), `INSERT INTO accounts (id) VALUES (10), (20);
INSERT INTO transfers (id, owner_id, approver_key, account__id) VALUES (30, 10, 20, 40)`)
		require.NoError(t, err)

		t.Run("Joinsの列別名が親の列と重なると、関連のIDが親の列に入る", func(t *testing.T) {
			t.Parallel()
			ctx := caseContext(t)
			q := s.query(ctx).Transfer
			row, err := q.WithContext(ctx).Joins(q.Account).Where(q.ID.Eq(30)).Take()
			require.NoError(t, err)
			assert.Equal(t, int64(20), row.AccountID)
			assert.Nil(t, row.Account)
		})

		t.Run("先読みなら親の列と関連のIDをそれぞれ読み取れる", func(t *testing.T) {
			t.Parallel()
			ctx := caseContext(t)
			q := s.query(ctx).Transfer
			row, err := q.WithContext(ctx).Preload(q.Account).Where(q.ID.Eq(30)).Take()
			require.NoError(t, err)
			require.NotNil(t, row.Account)
			assert.Equal(t, int64(40), row.AccountID)
			assert.Equal(t, int64(20), row.Account.ID)
		})
	})
}

func (s samples) create(ctx context.Context, row *model.TypeSample, omit ...field.Expr) error {
	q := s.query(ctx).TypeSample
	return q.WithContext(ctx).Omit(append(omit, q.CreatedAt, q.UpdatedAt)...).Create(row)
}

func (s samples) take(t *testing.T, id uuid.UUID) *model.TypeSample {
	t.Helper()
	ctx := caseContext(t)
	q := s.query(ctx).TypeSample
	row, err := q.WithContext(ctx).Where(q.ID.Eq(id)).Take()
	require.NoError(t, err)
	return row
}

func (s samples) text(t *testing.T, id uuid.UUID, expr string) any {
	t.Helper()
	var got *string
	require.NoError(t, s.db.QueryRow(caseContext(t), "SELECT ("+expr+")::text FROM type_samples WHERE id = $1", id.String()).Scan(&got))
	return show(got, func(v string) any { return v })
}

func (s samples) manager(t *testing.T) tx.Manager {
	t.Helper()
	return driver.NewTransactionManager(
		s.db, config.NewDatabaseConfig(config.MockConfigForTest(t)), logging.NewTestLogger(t), clocktestkit.NewNoopSleeper(t))
}

func (s samples) otherRow(t *testing.T) func(*testing.T) {
	t.Helper()
	other := newSample(t)
	other.Source = new("other")
	require.NoError(t, s.create(caseContext(t), other))
	before := s.text(t, other.ID, "type_samples")
	return func(t *testing.T) {
		t.Helper()
		assert.Equal(t, before, s.text(t, other.ID, "type_samples"))
	}
}

func (s samples) statements(prefix string) []statement {
	var found []statement
	for _, fields := range s.sent() {
		text, _ := fields[logging.RawQueryKey].(string)
		if strings.HasPrefix(text, prefix) {
			args, _ := fields[logging.QueryArgsCountKey].(int64)
			found = append(found, statement{sql: text, args: args})
		}
	}
	return found
}

func (s samples) statement(t *testing.T, prefix string) statement {
	t.Helper()
	found := s.statements(prefix)
	require.Len(t, found, 1)
	return found[0]
}

func (s samples) insert(t *testing.T) insert {
	t.Helper()
	sent := s.statement(t, `INSERT INTO "type_samples" (`)
	sql := sent.sql
	_, rest, _ := strings.Cut(sql, "(")
	columns, rest, found := strings.Cut(rest, ") VALUES (")
	require.True(t, found, sql)
	rest, _, _ = strings.Cut(rest, " RETURNING ")
	names, exprs := strings.Split(columns, ","), strings.Split(strings.TrimSuffix(rest, ")"), ",")
	require.Len(t, exprs, len(names), sql)
	values := make(map[string]string, len(names))
	for i, name := range names {
		values[strings.Trim(name, `"`)] = exprs[i]
	}
	return insert{values: values, args: sent.args}
}

func (i insert) requireSingleArg(t *testing.T, column string) {
	t.Helper()
	require.Regexp(t, `^\$\d+$`, i.values[column])
	require.Equal(t, int64(len(i.values)), i.args)
}

func newSample(t *testing.T) *model.TypeSample {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)
	return &model.TypeSample{ID: id}
}

func show[T any](v *T, text func(T) any) any {
	if v == nil {
		return nil
	}
	return text(*v)
}

type typeCase struct {
	set      func(*model.TypeSample)
	read     func(*model.TypeSample) any
	wantRead any
	expr     string
	wantText any
}

func roundTrips(schema testkit.IsolatedSchema, c typeCase) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		s := openSamples(t, schema)
		row := newSample(t)
		c.set(row)
		require.NoError(t, s.create(caseContext(t), row))

		assert.Equal(t, c.wantRead, c.read(s.take(t, row.ID)))
		assert.Equal(t, c.wantText, s.text(t, row.ID, c.expr))
	}
}

func TestTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		schema := newSchema(t)
		const number = "12345678901234567890.123456789012345678"
		amount, err := decimal.Parse(number)
		require.NoError(t, err)
		at := time.Date(2026, time.January, 2, 12, 4, 5, 123456000, time.FixedZone("UTC+9", 9*60*60))
		const doc = `{"a": {"b": [1, null, "x"]}, "n": null}`
		hexOf := func(s *model.TypeSample) any {
			return show(s.Raw, func(b []byte) any { return hex.EncodeToString(b) })
		}

		t.Run("UUID は、書いた値がそのまま読める", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			const text = "00000000-0000-4000-8000-0000000000ab"
			id, err := uuid.Parse(text)
			require.NoError(t, err)
			require.NoError(t, s.create(caseContext(t), &model.TypeSample{ID: id}))

			assert.Equal(t, text, s.take(t, id).ID.String())
			assert.Equal(t, text, s.text(t, id, "id"))
		})

		t.Run("NUMERIC は、整数部 20 桁と小数部 18 桁を落とさない", roundTrips(schema, typeCase{
			set: func(s *model.TypeSample) { s.Amount = &amount },
			read: func(s *model.TypeSample) any {
				return show(s.Amount, func(d decimal.Decimal) any { return d.String() })
			},
			wantRead: number, expr: "amount", wantText: number,
		}))

		t.Run("TIMESTAMPTZ は、UTC でない時刻を渡しても、マイクロ秒まで同じ時点を指す", roundTrips(schema, typeCase{
			set: func(s *model.TypeSample) { s.OccurredAt = &at },
			read: func(s *model.TypeSample) any {
				return show(s.OccurredAt, func(at time.Time) any { return at.UTC().Format(time.RFC3339Nano) })
			},
			wantRead: "2026-01-02T03:04:05.123456Z",
			expr:     "occurred_at AT TIME ZONE 'UTC'", wantText: "2026-01-02 03:04:05.123456",
		}))

		t.Run("列挙型は、定義した値がそのまま読める", roundTrips(schema, typeCase{
			set:      func(s *model.TypeSample) { s.Kind = new("inactive") },
			read:     func(s *model.TypeSample) any { return show(s.Kind, func(v string) any { return v }) },
			wantRead: "inactive", expr: "kind", wantText: "inactive",
		}))

		t.Run("JSONB は、入れ子と配列と null を含む文書が、同じ意味で読める", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			row.Doc = new(doc)
			require.NoError(t, s.create(caseContext(t), row))

			got := s.take(t, row.ID).Doc
			require.NotNil(t, got)
			assert.JSONEq(t, doc, *got)
			assert.Equal(t, "true", s.text(t, row.ID, "doc = '"+doc+"'::jsonb"))
		})

		t.Run("BYTEA は、00 と ff を含む値がそのまま読める", roundTrips(schema, typeCase{
			set:  func(s *model.TypeSample) { s.Raw = &[]byte{0x00, 0xff, 0x10, 0xab} },
			read: hexOf, wantRead: "00ff10ab", expr: "encode(raw, 'hex')", wantText: "00ff10ab",
		}))

		t.Run("BYTEA の長さ 0 は、NULL にならない", roundTrips(schema, typeCase{
			set:  func(s *model.TypeSample) { s.Raw = &[]byte{} },
			read: hexOf, wantRead: "", expr: "encode(raw, 'hex')", wantText: "",
		}))

		t.Run("BYTEA の NULL は、長さ 0 の値にならない", roundTrips(schema, typeCase{
			set:  func(s *model.TypeSample) { s.Raw = nil },
			read: hexOf, wantRead: nil, expr: "encode(raw, 'hex')", wantText: nil,
		}))
	})
}

type arrayCase[T any] struct {
	column   string
	field    func(*model.TypeSample) **[]*T
	value    *[]*T
	wantJSON any
}

func keepsArray[T any](schema testkit.IsolatedSchema, c arrayCase[T]) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		s := openSamples(t, schema)
		row := newSample(t)
		*c.field(row) = c.value
		require.NoError(t, s.create(caseContext(t), row))

		assert.Equal(t, c.value, *c.field(s.take(t, row.ID)))
		stored := s.text(t, row.ID, "to_jsonb("+c.column+")")
		want, wantText := c.wantJSON.(string)
		got, gotText := stored.(string)
		if assert.Equal(t, wantText, gotText) && wantText {
			assert.JSONEq(t, want, got)
		}
		s.insert(t).requireSingleArg(t, c.column)
	}
}

func TestArrays(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		schema := newSchema(t)
		const text1, text2 = "00000000-0000-4000-8000-0000000000a1", "00000000-0000-4000-8000-0000000000a2"
		id1, err := uuid.Parse(text1)
		require.NoError(t, err)
		id2, err := uuid.Parse(text2)
		require.NoError(t, err)
		uuids := func(want any, v *[]*uuid.UUID) func(*testing.T) {
			return keepsArray(schema, arrayCase[uuid.UUID]{
				column: "uuids", field: func(s *model.TypeSample) **[]*uuid.UUID { return &s.Uuids }, value: v, wantJSON: want,
			})
		}
		texts := func(want any, v *[]*string) func(*testing.T) {
			return keepsArray(schema, arrayCase[string]{
				column: "texts", field: func(s *model.TypeSample) **[]*string { return &s.Texts }, value: v, wantJSON: want,
			})
		}
		smalls := func(want any, v *[]*int16) func(*testing.T) {
			return keepsArray(schema, arrayCase[int16]{
				column: "smalls", field: func(s *model.TypeSample) **[]*int16 { return &s.Smalls }, value: v, wantJSON: want,
			})
		}

		t.Run("UUID の配列は、順序と重複を保つ",
			uuids(`["`+text2+`", "`+text2+`", "`+text1+`"]`, &[]*uuid.UUID{&id2, &id2, &id1}))
		t.Run("UUID の配列は、要素の NULL を保つ", uuids(`["`+text1+`", null, "`+text2+`"]`, &[]*uuid.UUID{&id1, nil, &id2}))
		t.Run("UUID の空の配列は、NULL にならない", uuids("[]", &[]*uuid.UUID{}))
		t.Run("UUID の配列全体の NULL は、空の配列にならない", uuids(nil, nil))

		t.Run("TEXT の配列は、順序と重複を保つ", texts(`["b", "b", "a"]`, &[]*string{new("b"), new("b"), new("a")}))
		t.Run("TEXT の配列は、要素の NULL を保つ", texts(`["a", null, "b"]`, &[]*string{new("a"), nil, new("b")}))
		t.Run("TEXT の空の配列は、NULL にならない", texts("[]", &[]*string{}))
		t.Run("TEXT の配列全体の NULL は、空の配列にならない", texts(nil, nil))
		t.Run("TEXT の配列は、空文字と、配列の書式で意味を持つ文字を保つ", texts(
			`["", "a,b", "{x}", "\"q\"", "\\", "NULL", " 空白 "]`,
			&[]*string{new(""), new("a,b"), new("{x}"), new(`"q"`), new(`\`), new("NULL"), new(" 空白 ")}))

		t.Run("SMALLINT の配列は、両端の値と、順序と重複を保つ", smalls("[32767, 32767, -32768]",
			&[]*int16{new(int16(32767)), new(int16(32767)), new(int16(-32768))}))
		t.Run("SMALLINT の配列は、要素の NULL を保つ", smalls("[-32768, null, 32767]",
			&[]*int16{new(int16(-32768)), nil, new(int16(32767))}))
		t.Run("SMALLINT の空の配列は、NULL にならない", smalls("[]", &[]*int16{}))
		t.Run("SMALLINT の配列全体の NULL は、空の配列にならない", smalls(nil, nil))
	})
}

func keepsValue(schema testkit.IsolatedSchema, column string, want any, set func(*model.TypeSample)) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		s := openSamples(t, schema)
		row := newSample(t)
		set(row)
		require.NoError(t, s.create(caseContext(t), row))

		s.insert(t).requireSingleArg(t, column)
		assert.Equal(t, want, s.text(t, row.ID, column))
	}
}

func fillsDefault(
	schema testkit.IsolatedSchema, column, want string, omit func(*query.Query) field.Expr,
) func(*testing.T) {
	return func(t *testing.T) {
		t.Parallel()
		s := openSamples(t, schema)
		row := newSample(t)
		ctx := caseContext(t)
		require.NoError(t, s.create(ctx, row, omit(s.query(ctx))))

		assert.NotContains(t, s.insert(t).values, column)
		assert.Equal(t, want, s.text(t, row.ID, column))
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		schema := newSchema(t)

		t.Run("整数の 0 は、既定値に置き換わらない",
			keepsValue(schema, "default_integer", "0", func(s *model.TypeSample) { s.DefaultInteger = new(int32(0)) }))
		t.Run("整数の NULL は、既定値に置き換わらない",
			keepsValue(schema, "default_integer", nil, func(s *model.TypeSample) { s.DefaultInteger = nil }))
		t.Run("整数の列を省くと、DB の既定値が入る",
			fillsDefault(schema, "default_integer", "7", func(q *query.Query) field.Expr { return q.TypeSample.DefaultInteger }))

		t.Run("真偽値の false は、既定値に置き換わらない",
			keepsValue(schema, "default_boolean", "false", func(s *model.TypeSample) { s.DefaultBoolean = new(false) }))
		t.Run("真偽値の NULL は、既定値に置き換わらない",
			keepsValue(schema, "default_boolean", nil, func(s *model.TypeSample) { s.DefaultBoolean = nil }))
		t.Run("真偽値の列を省くと、DB の既定値が入る",
			fillsDefault(schema, "default_boolean", "true", func(q *query.Query) field.Expr { return q.TypeSample.DefaultBoolean }))

		t.Run("空文字は、既定値に置き換わらない",
			keepsValue(schema, "default_text", "", func(s *model.TypeSample) { s.DefaultText = new("") }))
		t.Run("文字列の NULL は、既定値に置き換わらない",
			keepsValue(schema, "default_text", nil, func(s *model.TypeSample) { s.DefaultText = nil }))
		t.Run("文字列の列を省くと、DB の既定値が入る",
			fillsDefault(schema, "default_text", "default", func(q *query.Query) field.Expr { return q.TypeSample.DefaultText }))

		t.Run("要素のある配列は、既定値に置き換わらない",
			keepsValue(schema, "default_texts", "{a,b}", func(s *model.TypeSample) { s.DefaultTexts = &[]*string{new("a"), new("b")} }))
		t.Run("空の配列は、既定値に置き換わらない",
			keepsValue(schema, "default_texts", "{}", func(s *model.TypeSample) { s.DefaultTexts = &[]*string{} }))
		t.Run("配列の NULL は、既定値に置き換わらない",
			keepsValue(schema, "default_texts", nil, func(s *model.TypeSample) { s.DefaultTexts = nil }))
		t.Run("配列の列を省くと、DB の既定値が入る",
			fillsDefault(schema, "default_texts", "{fallback}", func(q *query.Query) field.Expr { return q.TypeSample.DefaultTexts }))
	})
}

// inTx は、fn の書き込みと expr の読み取りを同じ tx で行い、どちらの now() も同じ時刻にします。
func (s samples) inTx(t *testing.T, id uuid.UUID, expr string, fn func(context.Context) error) bool {
	t.Helper()
	var got bool
	require.NoError(t, s.manager(t).Do(caseContext(t), func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			return err
		}
		return driver.Gorm(ctx, s.db).Raw("SELECT "+expr+" FROM type_samples WHERE id = $1", id.String()).Scan(&got).Error
	}))
	return got
}

func TestDBTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		schema := newSchema(t)

		t.Run("時刻の列を省いて作ると、同じ tx の now() が入る", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			assert.True(t, s.inTx(t, row.ID, "created_at = now() AND updated_at = now()",
				func(ctx context.Context) error { return s.create(ctx, row) }))
			values := s.insert(t).values
			assert.NotContains(t, values, "created_at")
			assert.NotContains(t, values, "updated_at")
		})

		t.Run("作るときに渡した時刻は、零値でも、アプリの時刻に替わらない", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			ctx := caseContext(t)
			require.NoError(t, s.query(ctx).TypeSample.WithContext(ctx).Create(row))
			const zero = "0001-01-01 00:00:00"
			assert.Equal(t, zero, s.text(t, row.ID, "created_at AT TIME ZONE 'UTC'"))
			assert.Equal(t, zero, s.text(t, row.ID, "updated_at AT TIME ZONE 'UTC'"))
		})

		t.Run("更新で Now() を入れると、SQL の NOW() を送り、同じ tx の now() が入る", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			require.NoError(t, s.create(caseContext(t), row))
			createdAt := s.text(t, row.ID, "created_at")
			unchanged := s.otherRow(t)
			var updated int64
			assert.True(t, s.inTx(t, row.ID, "updated_at = now()", func(ctx context.Context) error {
				q := s.query(ctx).TypeSample
				info, err := q.WithContext(ctx).Where(q.ID.Eq(row.ID)).
					UpdateSimple(q.UpdatedAt.SetCol(field.NewTime("", "").Now()))
				updated = info.RowsAffected
				return err
			}))
			assert.Equal(t, int64(1), updated)
			assert.Equal(t, createdAt, s.text(t, row.ID, "created_at"))
			unchanged(t)
			sql := s.statement(t, `UPDATE "type_samples"`).sql
			assert.Contains(t, sql, `"updated_at"=NOW()`)
		})

		t.Run("ほかの列だけを更新すると、updated_at は送らず、変わらない", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			require.NoError(t, s.create(caseContext(t), row))
			before := s.text(t, row.ID, "updated_at")
			ctx := caseContext(t)
			q := s.query(ctx).TypeSample
			_, err := q.WithContext(ctx).Where(q.ID.Eq(row.ID)).UpdateSimple(q.Source.Value("changed"))
			require.NoError(t, err)

			assert.Equal(t, "changed", s.text(t, row.ID, "source"))
			assert.Equal(t, before, s.text(t, row.ID, "updated_at"))
			sql := s.statement(t, `UPDATE "type_samples"`).sql
			assert.NotContains(t, sql, "updated_at")
		})

		t.Run("NULL を許す時刻の列は、NULL を渡すと NULL のまま、省くと同じ tx の now() が入る", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			null, omitted := newSample(t).ID, newSample(t).ID
			m := s.manager(t)
			var got string
			require.NoError(t, m.Do(caseContext(t), func(ctx context.Context) error {
				q := s.query(ctx).NullableTimeSample
				if err := q.WithContext(ctx).Create(&model.NullableTimeSample{ID: null}); err != nil {
					return err
				}
				if err := q.WithContext(ctx).Omit(q.CreatedAt, q.UpdatedAt).
					Create(&model.NullableTimeSample{ID: omitted}); err != nil {
					return err
				}
				return driver.Gorm(ctx, s.db).Raw(`SELECT
bool_and(created_at IS NULL AND updated_at IS NULL) FILTER (WHERE id = $1) || ' ' ||
bool_and(created_at = now() AND updated_at = now()) FILTER (WHERE id = $2)
FROM nullable_time_samples`, null.String(), omitted.String()).Scan(&got).Error
			}))
			assert.Equal(t, "true true", got)
			sent := s.statements(`INSERT INTO "nullable_time_samples"`)
			require.Len(t, sent, 2)
			for _, column := range []string{"created_at", "updated_at"} {
				assert.Contains(t, sent[0].sql, column)
				assert.NotContains(t, sent[1].sql, column)
			}
		})
	})
}

func TestGeneratedColumn(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		schema := newSchema(t)

		t.Run("生成列に値を入れた行を作っても、生成列は送らず、元の列から決まる", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			row.Source, row.SourceUpper, row.SourceLength = new("abc"), new("ignored"), new(int32(99))
			require.NoError(t, s.create(caseContext(t), row))

			values := s.insert(t).values
			assert.NotContains(t, values, "source_upper")
			assert.NotContains(t, values, "source_length")
			assert.Equal(t, "ABC", s.text(t, row.ID, "source_upper"))
			assert.Equal(t, "3", s.text(t, row.ID, "source_length"))
			got := s.take(t, row.ID)
			assert.Equal(t, new("ABC"), got.SourceUpper)
			assert.Equal(t, new(int32(3)), got.SourceLength)
		})

		t.Run("生成列に値を入れた行で更新しても、生成列は送らず、元の列に追随する", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, schema)
			row := newSample(t)
			row.Source = new("abc")
			require.NoError(t, s.create(caseContext(t), row))
			unchanged := s.otherRow(t)
			ctx := caseContext(t)
			q := s.query(ctx).TypeSample
			info, err := q.WithContext(ctx).Where(q.ID.Eq(row.ID)).
				Updates(&model.TypeSample{Source: new("vwxyz"), SourceUpper: new("ignored"), SourceLength: new(int32(99))})
			require.NoError(t, err)
			assert.Equal(t, int64(1), info.RowsAffected)
			unchanged(t)

			sql := s.statement(t, `UPDATE "type_samples"`).sql
			assert.Contains(t, sql, `"source"`)
			assert.NotContains(t, sql, "source_upper")
			assert.NotContains(t, sql, "source_length")
			assert.Equal(t, "VWXYZ", s.text(t, row.ID, "source_upper"))
			assert.Equal(t, "5", s.text(t, row.ID, "source_length"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成列を名指しで更新すると、PostgreSQL が拒み、行は変わらない", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, newSchema(t))
			row := newSample(t)
			row.Source = new("abc")
			require.NoError(t, s.create(caseContext(t), row))
			before := s.text(t, row.ID, "type_samples")
			ctx := caseContext(t)
			q := s.query(ctx).TypeSample
			_, err := q.WithContext(ctx).Where(q.ID.Eq(row.ID)).UpdateSimple(q.SourceUpper.Value("XYZ"))

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, "428C9", pgErr.Code)
			assert.Equal(t, before, s.text(t, row.ID, "type_samples"))
		})
	})
}

type columnType struct{ Name, Type string }

type untaggedArray struct {
	Texts *[]*string `gorm:"column:texts"`
}

func TestTypeTag(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("TypeSample の type タグは、どの列も、PostgreSQL が返す型と同じになる", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, newSchema(t))
			ctx := caseContext(t)
			rows, err := s.db.Query(ctx, `SELECT attname, format_type(atttypid, atttypmod) FROM pg_attribute
WHERE attrelid = 'type_samples'::regclass AND attnum > 0 AND NOT attisdropped ORDER BY attnum`)
			require.NoError(t, err)
			want, err := pgx.CollectRows(rows, pgx.RowToStructByPos[columnType])
			require.NoError(t, err)

			stmt := &gorm.Statement{DB: driver.Gorm(ctx, s.db)}
			require.NoError(t, stmt.Parse(&model.TypeSample{}))
			got := make([]columnType, 0, len(want))
			for _, f := range stmt.Schema.Fields {
				got = append(got, columnType{Name: f.DBName, Type: f.TagSettings["TYPE"]})
			}
			assert.ElementsMatch(t, want, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配列の列に type タグが無いと、GORM は model を読めない", func(t *testing.T) {
			t.Parallel()
			s := openSamples(t, testkit.NewIsolatedSchema(t))
			stmt := &gorm.Statement{DB: driver.Gorm(caseContext(t), s.db)}
			require.ErrorIs(t, stmt.Parse(&untaggedArray{}), schema.ErrUnsupportedDataType)
		})
	})
}
