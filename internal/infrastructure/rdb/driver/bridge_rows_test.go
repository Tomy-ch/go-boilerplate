package driver

import (
	"context"
	"testing"
	"time"

	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	bridgeUUID = "0193a1c0-0001-7000-8000-000000000001"

	valuesSQL = `SELECT NULL::text, ''::text, NULL::bytea, ''::bytea, '\x00ff'::bytea, NULL::int4[], '{}'::int4[],
		ARRAY['a', NULL]::text[], '` + bridgeUUID + `'::uuid, 12.340::numeric, '2026-12-28T01:02:03.456Z'::timestamptz,
		'{"a": [1, null]}'::jsonb, true, 9::bigint`
	threeRowsSQL     = "SELECT generate_series(1, 3)"
	noRowsSQL        = "SELECT 1 AS n WHERE false"
	thirdRowFailsSQL = "SELECT 6 / (3 - g) FROM generate_series(1, 5) AS g"
	badThenFailsSQL  = "SELECT CASE WHEN g = 3 THEN (1 / (3 - g))::text ELSE 'x' END FROM generate_series(1, 5) AS g"
)

var errRowScanner = xerrors.New("row scanner refused")

type rowsSeen struct {
	fields    []pgconn.FieldDescription
	values    [][]any
	raw       [][][]byte
	beforeTag string
	beforeErr string
	tag       string
	err       string
}

type rowSeen struct {
	value string
	err   string
}

type wholeRow struct {
	first int
	err   error
}

type sqlTypes struct {
	nullText, text     *string
	nullBytes, noBytes []byte
	bytes              []byte
	nullInts, noInts   []int32
	texts              []*string
	id                 uuid.UUID
	amount             decimal.Decimal
	at                 time.Time
	doc                []byte
	flag               bool
	n                  int64
}

func (w *wholeRow) ScanRow(rows pgx.Rows) error {
	if w.err != nil {
		return w.err
	}
	return rows.Scan(&w.first)
}

func queryRows(t *testing.T, q DBTX, query string) pgx.Rows {
	t.Helper()

	rows, err := q.Query(context.Background(), query)
	require.NoError(t, err)
	return rows
}

func bridgedRows(t *testing.T, query string) pgx.Rows {
	t.Helper()

	return queryRows(t, openBridge(t, sharedTestDriver(t)).bridge, query)
}

func readAll(t *testing.T, q DBTX, query string) rowsSeen {
	t.Helper()

	rows := queryRows(t, q, query)
	seen := rowsSeen{beforeTag: rows.CommandTag().String(), beforeErr: errText(rows.Err())}
	seen.fields = append(seen.fields, rows.FieldDescriptions()...)
	for rows.Next() {
		row := make([][]byte, 0, len(rows.RawValues()))
		for _, v := range rows.RawValues() {
			if v == nil {
				row = append(row, nil)
				continue
			}
			row = append(row, append([]byte{}, v...))
		}
		seen.raw = append(seen.raw, row)
		values, err := rows.Values()
		require.NoError(t, err)
		seen.values = append(seen.values, values)
	}
	seen.tag, seen.err = rows.CommandTag().String(), errText(rows.Err())
	return seen
}

func scanRow[T any](q DBTX, query string) (T, error) {
	var v T
	err := q.QueryRow(context.Background(), query).Scan(&v)
	return v, err
}

func Test_bufferRows(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("値・列・更新件数は、pgx の tx で読んだものと同じ", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowsSeen { return readAll(t, q, valuesSQL) })
			require.Len(t, direct.values, 1)
			assert.Equal(t, direct, bridged)
		})

		t.Run("0 行でも、列と更新件数は同じ", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowsSeen { return readAll(t, q, noRowsSQL) })
			require.Len(t, direct.fields, 1)
			assert.Equal(t, "n", direct.fields[0].Name)
			assert.Equal(t, direct, bridged)
		})

		t.Run("接続を返した後に同じ接続で別の問い合わせをしても、列と行は変わらない", func(t *testing.T) {
			t.Parallel()

			f := openTracedBridge(t)
			rows, err := f.bridge.Query(context.Background(), "SELECT pg_backend_pid() AS pid, 'before'::text AS word")
			require.NoError(t, err)
			require.NoError(t, f.tx.Rollback())
			require.NoError(t, f.conn.Close())

			var reusedPID int
			for range 3 {
				var number int64
				var words []string
				require.NoError(t, f.db.QueryRow(context.Background(),
					"SELECT 7::bigint AS number, ARRAY['overwritten', 'overwritten']::text[] AS words, pg_backend_pid() AS other",
				).Scan(&number, &words, &reusedPID))
			}

			require.Len(t, rows.FieldDescriptions(), 2)
			assert.Equal(t, "pid", rows.FieldDescriptions()[0].Name)
			assert.Equal(t, uint32(pgtype.Int4OID), rows.FieldDescriptions()[0].DataTypeOID)
			assert.Equal(t, "word", rows.FieldDescriptions()[1].Name)
			assert.Equal(t, uint32(pgtype.TextOID), rows.FieldDescriptions()[1].DataTypeOID)
			var pid int
			var word string
			require.True(t, rows.Next())
			require.NoError(t, rows.Scan(&pid, &word))
			assert.Equal(t, reusedPID, pid)
			assert.Equal(t, "before", word)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("3 行目で失敗する問い合わせは、先の 2 行を見せてからエラーになる", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowsSeen { return readAll(t, q, thirdRowFailsSQL) })
			require.Len(t, direct.raw, 2)
			assert.Empty(t, direct.beforeErr)
			assert.Contains(t, direct.err, pgErrDivisionByZero)
			assert.Equal(t, direct, bridged)
		})
	})
}

func Test_bufferedRows_Close(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("途中で閉じても更新件数が分かり、その後は行を返さず、2 度閉じられる", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) string {
				rows := queryRows(t, q, threeRowsSQL)
				require.True(t, rows.Next())
				rows.Close()
				rows.Close()
				assert.False(t, rows.Next())
				require.NoError(t, rows.Err())
				return rows.CommandTag().String()
			})
			assert.Equal(t, "SELECT 3", direct)
			assert.Equal(t, direct, bridged)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("失敗の前の行で閉じても、後の行のエラーが分かる", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) string {
				rows := queryRows(t, q, thirdRowFailsSQL)
				require.True(t, rows.Next())
				rows.Close()
				requirePgCode(t, rows.Err(), pgErrDivisionByZero)
				return errText(rows.Err())
			})
			assert.Equal(t, direct, bridged)
		})
	})
}

func Test_bufferedRows_Err(t *testing.T) {
	t.Parallel()

	rows := bridgedRows(t, thirdRowFailsSQL)
	require.True(t, rows.Next())
	require.NoError(t, rows.Err())
	require.True(t, rows.Next())
	require.NoError(t, rows.Err())
	require.False(t, rows.Next())
	requirePgCode(t, rows.Err(), pgErrDivisionByZero)
}

func Test_bufferedRows_CommandTag(t *testing.T) {
	t.Parallel()

	rows := bridgedRows(t, threeRowsSQL)
	require.True(t, rows.Next())
	assert.Equal(t, pgconn.CommandTag{}, rows.CommandTag())
	rows.Close()
	assert.Equal(t, int64(3), rows.CommandTag().RowsAffected())
}

func Test_bufferedRows_FieldDescriptions(t *testing.T) {
	t.Parallel()

	rows := bridgedRows(t, noRowsSQL)
	require.Len(t, rows.FieldDescriptions(), 1)
	assert.Equal(t, uint32(pgtype.Int4OID), rows.FieldDescriptions()[0].DataTypeOID)
	rows.Close()
}

func Test_bufferedRows_Next(t *testing.T) {
	t.Parallel()

	rows := bridgedRows(t, threeRowsSQL)
	assert.True(t, rows.Next())
	assert.True(t, rows.Next())
	assert.True(t, rows.Next())
	assert.False(t, rows.Next())
	assert.False(t, rows.Next())
	require.NoError(t, rows.Err())
}

func Test_bufferedRows_Scan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("NULL・空・配列・UUID・decimal・時刻・JSON は、pgx の tx と同じ値になる", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) sqlTypes {
				var v sqlTypes
				require.NoError(t, q.QueryRow(context.Background(), valuesSQL).Scan(
					&v.nullText, &v.text, &v.nullBytes, &v.noBytes, &v.bytes, &v.nullInts, &v.noInts,
					&v.texts, &v.id, &v.amount, &v.at, &v.doc, &v.flag, &v.n,
				))
				return v
			})
			assert.Nil(t, direct.nullBytes)
			assert.NotNil(t, direct.noBytes)
			assert.Equal(t, bridgeUUID, direct.id.String())
			assert.Equal(t, direct, bridged)
		})

		t.Run("行をまるごと受け取る変換先には、行を渡す", func(t *testing.T) {
			t.Parallel()

			rows := bridgedRows(t, threeRowsSQL)
			require.True(t, rows.Next())
			var w wholeRow
			require.NoError(t, rows.Scan(&w))
			assert.Equal(t, 1, w.first)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("変換に失敗すると行を閉じ、後の行のエラーではなく変換のエラーが残る", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) []string {
				rows := queryRows(t, q, badThenFailsSQL)
				require.True(t, rows.Next())
				var n int
				err := rows.Scan(&n)
				var argErr pgx.ScanArgError
				require.ErrorAs(t, err, &argErr)
				assert.False(t, rows.Next())
				return []string{errText(err), errText(rows.Err())}
			})
			assert.Equal(t, direct[0], direct[1])
			assert.Equal(t, direct, bridged)
		})

		t.Run("行をまるごと受け取る変換先が断ると、行を閉じてそのエラーが残る", func(t *testing.T) {
			t.Parallel()

			rows := bridgedRows(t, threeRowsSQL)
			require.True(t, rows.Next())
			require.ErrorIs(t, rows.Scan(&wholeRow{err: errRowScanner}), errRowScanner)
			require.ErrorIs(t, rows.Err(), errRowScanner)
			assert.False(t, rows.Next())
		})

		t.Run("変換先の数が違うエラーは、pgx の tx と同じ", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) string {
				rows := queryRows(t, q, threeRowsSQL)
				require.True(t, rows.Next())
				var a, b int
				require.Error(t, rows.Scan(&a, &b))
				return errText(rows.Err())
			})
			assert.Equal(t, direct, bridged)
		})
	})
}

func Test_bufferedRows_Values(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の対応が無い列は、pgx の tx と同じく文字列かバイト列になる", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowsSeen {
				return readAll(t, q, "SELECT 'english'::regconfig, '10:20:10,14,15'::pg_snapshot")
			})
			require.Len(t, direct.values, 1)
			assert.Equal(t, direct, bridged)
		})

		t.Run("型の対応が無いバイナリの列は、行と別のバイト列になる", func(t *testing.T) {
			t.Parallel()

			raw := []byte{1, 2}
			r := &bufferedRows{
				typeMap: pgtype.NewMap(), current: [][]byte{raw},
				fields: []pgconn.FieldDescription{{DataTypeOID: 1, Format: pgtype.BinaryFormatCode}},
			}
			got, err := r.Values()
			require.NoError(t, err)
			raw[0] = 9
			assert.Equal(t, []any{[]byte{1, 2}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("行へ進む前に呼ぶと、pgx の tx と同じく、行を閉じてエラーが残る", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) bool {
				rows := queryRows(t, q, threeRowsSQL)
				_, err := rows.Values()
				require.Error(t, err)
				require.ErrorIs(t, rows.Err(), err)
				return rows.Next()
			})
			assert.False(t, direct)
			assert.Equal(t, direct, bridged)
		})

		t.Run("閉じた後はエラー", func(t *testing.T) {
			t.Parallel()

			rows := bridgedRows(t, threeRowsSQL)
			rows.Close()
			_, err := rows.Values()
			require.ErrorIs(t, err, errRowsClosed)
		})

		t.Run("変換できない値なら、行を閉じてそのエラーが残る", func(t *testing.T) {
			t.Parallel()

			r := &bufferedRows{
				typeMap: pgtype.NewMap(), current: [][]byte{{1}},
				fields: []pgconn.FieldDescription{{DataTypeOID: pgtype.Int4OID, Format: pgtype.BinaryFormatCode}},
			}
			_, err := r.Values()
			require.Error(t, err)
			require.ErrorIs(t, r.Err(), err)
			assert.True(t, r.closed)
		})
	})
}

func Test_bufferedRows_RawValues(t *testing.T) {
	t.Parallel()

	rows := bridgedRows(t, "SELECT 'a'::text, NULL::text, ''::text")
	require.True(t, rows.Next())
	assert.Equal(t, [][]byte{[]byte("a"), nil, {}}, rows.RawValues())
	rows.Close()
	assert.Nil(t, rows.RawValues())
}

func Test_bufferedRows_Conn(t *testing.T) {
	t.Parallel()

	assert.Nil(t, bridgedRows(t, threeRowsSQL).Conn())
}

func Test_bufferedRows_TypeMap(t *testing.T) {
	t.Parallel()

	f := openBridge(t, sharedTestDriver(t))
	rows := queryRows(t, f.bridge, threeRowsSQL)
	require.NoError(t, f.bridge.use(context.Background(), func(c *pgx.Conn) error {
		assert.NotSame(t, c.TypeMap(), rows.TypeMap())
		return nil
	}))
	assert.NotNil(t, rows.TypeMap())
}

func Test_bufferedRows_decode(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の対応がある列は、その型の値になる", func(t *testing.T) {
			t.Parallel()

			r := &bufferedRows{typeMap: pgtype.NewMap()}
			got, err := r.decode(pgconn.FieldDescription{DataTypeOID: pgtype.Int4OID, Format: pgtype.TextFormatCode}, []byte("7"))
			require.NoError(t, err)
			assert.Equal(t, int32(7), got)
		})

		t.Run("型の対応が無いテキストの列は、文字列になる", func(t *testing.T) {
			t.Parallel()

			r := &bufferedRows{typeMap: pgtype.NewMap()}
			got, err := r.decode(pgconn.FieldDescription{DataTypeOID: 1, Format: pgtype.TextFormatCode}, []byte("7"))
			require.NoError(t, err)
			assert.Equal(t, "7", got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("型の対応も形式も分からない列は、エラー", func(t *testing.T) {
			t.Parallel()

			r := &bufferedRows{typeMap: pgtype.NewMap()}
			_, err := r.decode(pgconn.FieldDescription{DataTypeOID: 1, Format: 9}, []byte("7"))
			require.ErrorIs(t, err, errUnknownFormat)
		})
	})
}

func Test_bufferedRows_fail(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("エラーが無ければ行を閉じない", func(t *testing.T) {
			t.Parallel()

			r := &bufferedRows{}
			require.NoError(t, r.fail(nil))
			assert.False(t, r.closed)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("先に残したエラーを、後のエラーで置き換えない", func(t *testing.T) {
			t.Parallel()

			errLater := xerrors.New("later")
			r := &bufferedRows{endErr: xerrors.New("end")}
			require.ErrorIs(t, r.fail(errRowScanner), errRowScanner)
			require.ErrorIs(t, r.fail(errLater), errLater)
			require.ErrorIs(t, r.Err(), errRowScanner)
			assert.True(t, r.closed)
		})
	})
}

func Test_bufferedRow_Scan(t *testing.T) {
	t.Parallel()

	see := func(q DBTX, query string) rowSeen {
		v, err := scanRow[string](q, query)
		return rowSeen{value: v, err: errText(err)}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("複数行でも先頭の行を返す", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowSeen {
				return see(q, "SELECT v FROM (VALUES ('a'), ('b')) AS x (v)")
			})
			assert.Equal(t, rowSeen{value: "a"}, direct)
			assert.Equal(t, direct, bridged)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("0 行なら ErrNoRows", func(t *testing.T) {
			t.Parallel()

			_, err := scanRow[int](openBridge(t, sharedTestDriver(t)).bridge, noRowsSQL)
			require.ErrorIs(t, err, pgx.ErrNoRows)
		})

		t.Run("準備に失敗したら、そのエラー", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowSeen { return see(q, "SELECT n FROM bridge_missing") })
			assert.Contains(t, direct.err, pgErrUndefinedTable)
			assert.Equal(t, direct, bridged)
		})

		t.Run("1 行も返る前に失敗したら、ErrNoRows ではなくそのエラー", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowSeen {
				return see(q, "SELECT (1 / (1 - g))::text FROM generate_series(1, 1) AS g")
			})
			assert.Contains(t, direct.err, pgErrDivisionByZero)
			assert.Equal(t, direct, bridged)
		})

		t.Run("先頭の行を変換できても後の行が失敗したら、値を入れてエラーを返す", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) rowSeen { return see(q, badThenFailsSQL) })
			assert.Equal(t, "x", direct.value)
			assert.Contains(t, direct.err, pgErrDivisionByZero)
			assert.Equal(t, direct, bridged)
		})

		t.Run("先頭の行の変換と後の行がどちらも失敗したら、変換のエラー", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) string {
				_, err := scanRow[int](q, badThenFailsSQL)
				var argErr pgx.ScanArgError
				require.ErrorAs(t, err, &argErr)
				return errText(err)
			})
			assert.Equal(t, direct, bridged)
		})

		t.Run("DriverBytes は、行があっても無くても断る", func(t *testing.T) {
			t.Parallel()

			direct, bridged := onBoth(t, func(q DBTX) []string {
				_, some := scanRow[pgtype.DriverBytes](q, "SELECT 'a'::text")
				_, none := scanRow[pgtype.DriverBytes](q, noRowsSQL)
				require.Error(t, some)
				return []string{errText(some), errText(none)}
			})
			assert.Equal(t, direct, bridged)
		})
	})
}
