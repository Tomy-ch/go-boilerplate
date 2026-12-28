package txpoc_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/infrastructure/rdb/gormpoc/gen/pg/model"
	"go-boilerplate/internal/infrastructure/rdb/txpoc"
	"go-boilerplate/internal/infrastructure/rdb/txpoc/pgverify"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	sampleID     = "00000000-0000-4000-8000-000000000001"
	otherSample  = "00000000-0000-4000-8000-000000000002"
	arrayU1      = "00000000-0000-4000-8000-0000000000a1"
	arrayU2      = "00000000-0000-4000-8000-0000000000a2"
	insertSample = `INSERT INTO "type_samples"`
	updateSample = `UPDATE "type_samples"`
	sampleDoc    = `{"a": {"b": [1, null, "x"]}, "n": null}`
)

type writeSampleFunc func(ctx context.Context, db *gorm.DB, row *model.TypeSample) error

func newSample(t *testing.T) *model.TypeSample {
	t.Helper()
	return newSampleWithID(t, sampleID)
}

func sampleRef(id uuid.UUID) rowRef {
	return rowRef{table: "type_samples", cond: "p.id = $1", args: []any{id.String()}}
}

func newSampleWithID(t *testing.T, text string) *model.TypeSample {
	t.Helper()
	id, err := uuid.Parse(text)
	require.NoError(t, err)
	return &model.TypeSample{ID: id}
}

func valueOf[T any](v *T, show func(T) any) any {
	if v == nil {
		return nil
	}
	return show(*v)
}

// elementsOf は、配列の列の値を、要素の NULL と、配列全体の NULL を残したまま、比べられる形にします。
func elementsOf[T any](v *[]*T, show func(T) any) any {
	return valueOf(v, func(items []*T) any {
		out := make([]any, 0, len(items))
		for _, item := range items {
			out = append(out, valueOf(item, show))
		}
		return out
	})
}

func plain[T any](v T) any { return v }

// writeSample は、write で row を入れて確定し、入れた間の通信と、Gen で読み直した行を返します。
func (e *pgEnv) writeSample(t *testing.T, row *model.TypeSample, write writeSampleFunc) (txpoc.PGWindow, *model.TypeSample) {
	t.Helper()
	ctx := context.Background()
	res := e.observeRow(t, sampleRef(row.ID), func(ctx context.Context, db *gorm.DB) error { return write(ctx, db, row) }, nil)
	assertCommitted(t, "", res)
	got, err := takeSample(ctx, e.gorm(ctx, t), row.ID)
	require.NoError(t, err)
	return res.window, got
}

// sampleText は、測定の外の接続で、newSample の行の expr を読んだ値です。expr の引数は $2 から数えます。NULL なら nil を返します。
func (e *pgEnv) sampleText(t *testing.T, expr string, args ...any) any {
	t.Helper()
	var got *string
	require.NoError(t, e.admin.QueryRow(context.Background(),
		"SELECT "+expr+" FROM "+e.table("type_samples")+" WHERE id = $1", append([]any{sampleID}, args...)...).Scan(&got))
	return valueOf(got, plain[string])
}

// sampleJSON は、測定の外の接続で読んだ列の値を、JSON の値にして返します。NULL なら nil を返します。
func (e *pgEnv) sampleJSON(t *testing.T, column string) any {
	t.Helper()
	text, ok := e.sampleText(t, "to_jsonb("+column+")::text").(string)
	if !ok {
		return nil
	}
	return decodeJSON(t, text)
}

func decodeJSON(t *testing.T, text string) any {
	t.Helper()
	var got any
	require.NoError(t, json.Unmarshal([]byte(text), &got))
	return got
}

// insertParts は、w の中で insert で始まる文が挙げた列と、その列に入れる値の式を、同じ順に返します。
func insertParts(t *testing.T, w txpoc.PGWindow, insert string) ([]string, []string) {
	t.Helper()
	_, rest, found := strings.Cut(sentShape(t, w, insert), "(")
	require.True(t, found)
	columns, rest, found := strings.Cut(rest, ") VALUES (")
	require.True(t, found)
	values, _, _ := strings.Cut(rest, " RETURNING ")
	return strings.Split(columns, ","), strings.Split(strings.TrimSuffix(values, ")"), ",")
}

func sendsColumn(t *testing.T, w txpoc.PGWindow, insert, column string) bool {
	t.Helper()
	columns, _ := insertParts(t, w, insert)
	return slices.Contains(columns, `"`+column+`"`)
}

func sentShape(t *testing.T, w txpoc.PGWindow, part string) string {
	t.Helper()
	return sentEvent(t, w, part).SQLShape
}

func sentEvent(t *testing.T, w txpoc.PGWindow, part string) pgverify.Event {
	t.Helper()
	found := sentEvents(w, part)
	require.Len(t, found, 1)
	return found[0]
}

// sentEvents は、w の中で送った文のうち、part を含むものです。
func sentEvents(w txpoc.PGWindow, part string) []pgverify.Event {
	var found []pgverify.Event
	for _, e := range w.Events {
		if e.Kind == "sent" && strings.Contains(e.SQLShape, part) {
			found = append(found, e)
		}
	}
	return found
}

// columnBinds は、入れた文が column のために使った bind の数です。どの列の値も単独の bind でなければ、数えられないので試験を止めます。
func columnBinds(t *testing.T, w txpoc.PGWindow, insert, column string) int {
	t.Helper()
	columns, values := insertParts(t, w, insert)
	require.Len(t, values, len(columns))
	for i, value := range values {
		require.Equal(t, "$"+strconv.Itoa(i+1), value)
	}
	require.Equal(t, new(len(values)), sentEvent(t, w, insert).BindCount)
	at := slices.Index(columns, `"`+column+`"`)
	require.NotEqual(t, -1, at)
	return strings.Count(values[at], "$")
}

func recordType(t *testing.T, id string, row *model.TypeSample, expr string, read func(*model.TypeSample) any) {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
	w, got := env.writeSample(t, row, createSample)
	recordPg(t, id, pgRecord(formGen, w, map[string]any{"genRead": read(got), "independentRead": env.sampleText(t, expr)}))
}

func recordBytes(t *testing.T, id string, raw *[]byte) {
	t.Helper()
	row := newSample(t)
	row.Raw = raw
	recordType(t, id, row, "encode(raw, 'hex')", func(s *model.TypeSample) any {
		return valueOf(s.Raw, func(b []byte) any { return hex.EncodeToString(b) })
	})
}

func TestPgPoCTypes(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUID は、書いた値がそのまま読める", func(t *testing.T) {
			t.Parallel()
			recordType(t, "PG-T01/uuid", newSample(t), "id::text", func(s *model.TypeSample) any { return s.ID.String() })
		})

		t.Run("NUMERIC は、整数部 20 桁と小数部 18 桁を落とさない", func(t *testing.T) {
			t.Parallel()
			row := newSample(t)
			amount, err := decimal.Parse("12345678901234567890.123456789012345678")
			require.NoError(t, err)
			row.Amount = &amount
			recordType(t, "PG-T01/numeric", row, "amount::text", func(s *model.TypeSample) any {
				return valueOf(s.Amount, func(d decimal.Decimal) any { return d.String() })
			})
		})

		t.Run("TIMESTAMPTZ は、UTC でない時刻を渡しても、マイクロ秒まで同じ時点を指す", func(t *testing.T) {
			t.Parallel()
			row := newSample(t)
			at := time.Date(2026, time.January, 2, 12, 4, 5, 123456000, time.FixedZone("UTC+9", 9*60*60))
			row.OccurredAt = &at
			recordType(t, "PG-T01/timestamptz", row, `to_char(occurred_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')`,
				func(s *model.TypeSample) any {
					return valueOf(s.OccurredAt, func(at time.Time) any { return at.UTC().Format(time.RFC3339Nano) })
				})
		})

		t.Run("enum は、定義した値がそのまま読める", func(t *testing.T) {
			t.Parallel()
			row := newSample(t)
			row.Kind = new("active")
			recordType(t, "PG-T01/enum", row, "kind::text", func(s *model.TypeSample) any { return valueOf(s.Kind, plain[string]) })
		})

		t.Run("JSONB は、入れ子と配列と null を含む文書が、同じ意味で読める", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newSample(t)
			row.Doc = new(sampleDoc)
			w, got := env.writeSample(t, row, createSample)
			require.NotNil(t, got.Doc)
			recordPg(t, "PG-T01/jsonb", pgRecord(formGen, w, map[string]any{
				"genReadEqual":         assert.ObjectsAreEqual(decodeJSON(t, sampleDoc), decodeJSON(t, *got.Doc)),
				"independentReadEqual": env.sampleText(t, "(doc = $2::jsonb)::text", sampleDoc) == "true",
			}))
		})

		t.Run("BYTEA は、00 と ff を含む値がそのまま読める", func(t *testing.T) {
			t.Parallel()
			recordBytes(t, "PG-T01/bytea-value", &[]byte{0x00, 0xff, 0x10, 0xab})
		})

		t.Run("BYTEA の長さ 0 は、NULL にならない", func(t *testing.T) {
			t.Parallel()
			recordBytes(t, "PG-T01/bytea-empty", &[]byte{})
		})

		t.Run("BYTEA の NULL は、長さ 0 の値にならない", func(t *testing.T) {
			t.Parallel()
			recordBytes(t, "PG-T01/bytea-null", nil)
		})
	})
}

// arrayName は、配列の試験で使う UUID を、期待値での名前にします。ほかの文字列はそのまま返します。
func arrayName(v string) string {
	switch v {
	case arrayU1:
		return "u1"
	case arrayU2:
		return "u2"
	}
	return v
}

func arrayNames(v any) any {
	items, _ := v.([]any)
	for i, item := range items {
		if text, ok := item.(string); ok {
			items[i] = arrayName(text)
		}
	}
	return v
}

// recordArray は、row を入れ、配列の列 column が 1 個の bind で送られ、Gen と別の接続のどちらから読んでも同じ中身かを記録します。
func recordArray(t *testing.T, id string, row *model.TypeSample, column string, read func(*model.TypeSample) any) {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
	w, got := env.writeSample(t, row, createSample)
	recordPg(t, id, pgRecord(formGen, w, map[string]any{
		"genRead": read(got), "independentRead": arrayNames(env.sampleJSON(t, column)), "binds": columnBinds(t, w, insertSample, column),
	}))
}

func parseUUIDs(t *testing.T) (*uuid.UUID, *uuid.UUID) {
	t.Helper()
	first, err := uuid.Parse(arrayU1)
	require.NoError(t, err)
	second, err := uuid.Parse(arrayU2)
	require.NoError(t, err)
	return &first, &second
}

func recordUUIDs(t *testing.T, id string, values *[]*uuid.UUID) {
	t.Helper()
	row := newSample(t)
	row.Uuids = values
	recordArray(t, id, row, "uuids", func(s *model.TypeSample) any {
		return elementsOf(s.Uuids, func(u uuid.UUID) any { return arrayName(u.String()) })
	})
}

func recordTexts(t *testing.T, id string, values *[]*string) {
	t.Helper()
	row := newSample(t)
	row.Texts = values
	recordArray(t, id, row, "texts", func(s *model.TypeSample) any { return elementsOf(s.Texts, plain[string]) })
}

func recordSmalls(t *testing.T, id string, values *[]*int16) {
	t.Helper()
	row := newSample(t)
	row.Smalls = values
	recordArray(t, id, row, "smalls", func(s *model.TypeSample) any { return elementsOf(s.Smalls, plain[int16]) })
}

func TestPgPoCArrays(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUID の配列は、順序と重複を保つ", func(t *testing.T) {
			t.Parallel()
			first, second := parseUUIDs(t)
			recordUUIDs(t, "PG-T02/uuid/order-duplicate", &[]*uuid.UUID{second, first, second})
		})

		t.Run("UUID の配列は、要素の NULL を保つ", func(t *testing.T) {
			t.Parallel()
			first, second := parseUUIDs(t)
			recordUUIDs(t, "PG-T02/uuid/null-element", &[]*uuid.UUID{first, nil, second})
		})

		t.Run("UUID の空の配列は、NULL にならない", func(t *testing.T) {
			t.Parallel()
			recordUUIDs(t, "PG-T02/uuid/empty", &[]*uuid.UUID{})
		})

		t.Run("UUID の配列全体の NULL は、空の配列にならない", func(t *testing.T) {
			t.Parallel()
			recordUUIDs(t, "PG-T02/uuid/null", nil)
		})

		t.Run("TEXT の配列は、順序と重複を保つ", func(t *testing.T) {
			t.Parallel()
			recordTexts(t, "PG-T02/text/order-duplicate", &[]*string{new("b"), new("a"), new("b")})
		})

		t.Run("TEXT の配列は、要素の NULL を保つ", func(t *testing.T) {
			t.Parallel()
			recordTexts(t, "PG-T02/text/null-element", &[]*string{new("a"), nil, new("b")})
		})

		t.Run("TEXT の空の配列は、NULL にならない", func(t *testing.T) {
			t.Parallel()
			recordTexts(t, "PG-T02/text/empty", &[]*string{})
		})

		t.Run("TEXT の配列全体の NULL は、空の配列にならない", func(t *testing.T) {
			t.Parallel()
			recordTexts(t, "PG-T02/text/null", nil)
		})

		t.Run("TEXT の配列は、空文字と、配列の書式で意味を持つ文字を保つ", func(t *testing.T) {
			t.Parallel()
			recordTexts(t, "PG-T02/text/special", &[]*string{
				new(""), new("a,b"), new("{x}"), new(`"q"`), new(`\`), new("NULL"), new(" 空白 "),
			})
		})

		t.Run("SMALLINT の配列は、両端の値と、順序と重複を保つ", func(t *testing.T) {
			t.Parallel()
			recordSmalls(t, "PG-T02/smallint/order-duplicate", &[]*int16{new(int16(32767)), new(int16(-32768)), new(int16(32767))})
		})

		t.Run("SMALLINT の配列は、要素の NULL を保つ", func(t *testing.T) {
			t.Parallel()
			recordSmalls(t, "PG-T02/smallint/null-element", &[]*int16{new(int16(-32768)), nil, new(int16(32767))})
		})

		t.Run("SMALLINT の空の配列は、NULL にならない", func(t *testing.T) {
			t.Parallel()
			recordSmalls(t, "PG-T02/smallint/empty", &[]*int16{})
		})

		t.Run("SMALLINT の配列全体の NULL は、空の配列にならない", func(t *testing.T) {
			t.Parallel()
			recordSmalls(t, "PG-T02/smallint/null", nil)
		})
	})
}

// recordDefault は、row を write で入れ、既定値のある列 column を送ったかと、保存された値を記録します。
func recordDefault(t *testing.T, id string, row *model.TypeSample, column string, write writeSampleFunc) {
	t.Helper()
	env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
	w, _ := env.writeSample(t, row, write)
	recordPg(t, id, pgRecord(formGen, w, map[string]any{
		"columnSent": sendsColumn(t, w, insertSample, column), "stored": env.sampleJSON(t, column),
	}))
}

func recordInteger(t *testing.T, id string, value *int32, write writeSampleFunc) {
	t.Helper()
	row := newSample(t)
	row.DefaultInteger = value
	recordDefault(t, id, row, "default_integer", write)
}

func recordBoolean(t *testing.T, id string, value *bool, write writeSampleFunc) {
	t.Helper()
	row := newSample(t)
	row.DefaultBoolean = value
	recordDefault(t, id, row, "default_boolean", write)
}

func recordText(t *testing.T, id string, value *string, write writeSampleFunc) {
	t.Helper()
	row := newSample(t)
	row.DefaultText = value
	recordDefault(t, id, row, "default_text", write)
}

func TestPgPoCDefaults(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("整数の 0 は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordInteger(t, "PG-T03/integer/zero", new(int32(0)), createSample)
		})

		t.Run("整数の NULL は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordInteger(t, "PG-T03/integer/null", nil, createSample)
		})

		t.Run("整数の列を省くと、DB の既定値が入る", func(t *testing.T) {
			t.Parallel()
			recordInteger(t, "PG-T03/integer/omitted", nil, createSampleWithoutInteger)
		})

		t.Run("真偽値の false は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordBoolean(t, "PG-T03/boolean/zero", new(false), createSample)
		})

		t.Run("真偽値の NULL は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordBoolean(t, "PG-T03/boolean/null", nil, createSample)
		})

		t.Run("真偽値の列を省くと、DB の既定値が入る", func(t *testing.T) {
			t.Parallel()
			recordBoolean(t, "PG-T03/boolean/omitted", nil, createSampleWithoutBoolean)
		})

		t.Run("空文字は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordText(t, "PG-T03/text/zero", new(""), createSample)
		})

		t.Run("文字列の NULL は、既定値に置き換わらない", func(t *testing.T) {
			t.Parallel()
			recordText(t, "PG-T03/text/null", nil, createSample)
		})

		t.Run("文字列の列を省くと、DB の既定値が入る", func(t *testing.T) {
			t.Parallel()
			recordText(t, "PG-T03/text/omitted", nil, createSampleWithoutText)
		})
	})
}

// atTxNow は、同じ tx の中で、ref の行の時刻の列が now() と等しいかを expr で調べます。
func (e *pgEnv) atTxNow(ctx context.Context, ref rowRef, expr string) (bool, error) {
	tx, err := ctxTx(ctx)
	if err != nil {
		return false, err
	}
	var equal bool
	err = tx.QueryRowContext(ctx, "SELECT "+expr+" FROM "+e.table(ref.table)+" p WHERE "+ref.cond, ref.args...).Scan(&equal)
	return equal, err
}

func TestPgPoCDBTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("時刻の列を省いて入れると、同じ tx の now() が入る", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newProduct(t, 1, "p1")
			var equal bool
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error {
				if err := createProductAtDBTime(ctx, db, row); err != nil {
					return err
				}
				var err error
				equal, err = env.atTxNow(ctx, productRef(row.ID), "created_at = now() AND updated_at = now()")
				return err
			}, nil)
			assertCommitted(t, "", res)
			recordPg(t, "PG-T04/insert", pgRecord(formGen, res.window, map[string]any{
				"equalsTxNow": equal,
				"appTimeSent": sendsColumn(t, res.window, insertProduct, "created_at") || sendsColumn(t, res.window, insertProduct, "updated_at"),
			}))
		})

		t.Run("NOW() で更新すると、同じ tx の now() が入り、ほかの行は変わらない", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			ctx := context.Background()
			row, other := newProduct(t, 1, "p1"), newProduct(t, 2, "p2")
			env.seedProducts(ctx, t, row, other)
			before, otherBefore := env.existingRow(ctx, t, row.ID), env.existingRow(ctx, t, other.ID)
			var equal bool
			res := env.observeWrite(t, row.ID, func(ctx context.Context, db *gorm.DB) error {
				if _, err := renameProduct(ctx, db, row.ID, 1, "renamed"); err != nil {
					return err
				}
				var err error
				equal, err = env.atTxNow(ctx, productRef(row.ID), "updated_at = now()")
				return err
			}, nil)
			assertCommitted(t, before, res)
			assert.Equal(t, int64(1), tapRows(t, res.window, updateProduct))
			assert.Equal(t, otherBefore, env.existingRow(ctx, t, other.ID))
			recordPg(t, "PG-T04/update", pgRecord(formGen, res.window, map[string]any{
				"equalsTxNow": equal, "appTimeSent": !strings.Contains(sentShape(t, res.window, updateProduct), `"updated_at"=NOW()`),
			}))
		})
	})
}

func TestPgPoCGenerated(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成列に値を入れた行を作っても、生成列は送らず、元の列から決まる", func(t *testing.T) {
			t.Parallel()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newSample(t)
			row.Source, row.SourceUpper = new("abc"), new("ignored")
			w, got := env.writeSample(t, row, createSample)
			recordPg(t, "PG-T05/insert", pgRecord(formGen, w, map[string]any{
				"generatedColumnSent": sendsColumn(t, w, insertSample, "source_upper"),
				"followsSource":       env.sampleJSON(t, "source_upper") == "ABC",
			}))
			assert.Equal(t, new("ABC"), got.SourceUpper)
		})

		t.Run("元の列を更新すると、生成列が追随し、ほかの行は変わらない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newSample(t)
			row.Source = new("abc")
			env.writeSample(t, row, createSample)
			other := newSampleWithID(t, otherSample)
			other.Source = new("abc")
			env.writeSample(t, other, createSample)
			before, err := env.storedRow(ctx, sampleRef(row.ID))
			require.NoError(t, err)
			otherBefore, err := env.storedRow(ctx, sampleRef(other.ID))
			require.NoError(t, err)
			res := env.observeRow(t, sampleRef(row.ID), func(ctx context.Context, db *gorm.DB) error {
				return changeSource(ctx, db, row.ID, "xyz")
			}, nil)
			assertCommitted(t, before, res)
			assert.Equal(t, int64(1), tapRows(t, res.window, updateSample))
			otherAfter, err := env.storedRow(ctx, sampleRef(other.ID))
			require.NoError(t, err)
			assert.Equal(t, otherBefore, otherAfter)
			recordPg(t, "PG-T05/update-source", pgRecord(formGen, res.window, map[string]any{
				"generatedColumnSent": strings.Contains(sentShape(t, res.window, updateSample), `"source_upper"`),
				"followsSource":       env.sampleJSON(t, "source_upper") == "XYZ",
			}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("生成列を明示的に更新すると、PostgreSQL が拒否し、行は変わらない", func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			env := newPgEnv(t, pgEnvOptions{ddl: pgFiles()})
			row := newSample(t)
			row.Source = new("abc")
			env.writeSample(t, row, createSample)
			before, err := env.storedRow(ctx, sampleRef(row.ID))
			require.NoError(t, err)
			db := env.gorm(ctx, t)
			mark := env.tap.Mark()
			writeErr := changeGenerated(ctx, db, row.ID, "XYZ")
			w := env.tap.Since(mark)
			after, err := env.storedRow(ctx, sampleRef(row.ID))
			require.NoError(t, err)
			recordPg(t, "PG-T05/explicit-update", pgRecord(formRaw, w, map[string]any{
				"sqlState": tapSQLState(w), "rowsUnchanged": after == before,
			}))
			requireSQLState(t, writeErr, "428C9")
		})
	})
}
