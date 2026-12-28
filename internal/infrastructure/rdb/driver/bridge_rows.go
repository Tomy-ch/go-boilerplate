package driver

import (
	"bytes"
	"slices"

	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	errRowsClosed    = xerrors.New("rows is closed")
	errNoCurrentRow  = xerrors.New("number of field descriptions must equal number of values")
	errUnknownFormat = xerrors.New("unknown format code")
	errScanDriverRaw = xerrors.New("cannot scan into *pgtype.DriverBytes from QueryRow")

	_ pgx.Rows = (*bufferedRows)(nil)
	_ pgx.Row  = (*bufferedRow)(nil)
)

// bufferedRows は、読み切った行を元の順で返します。結果を読む途中のエラーとコマンドタグは、
// 行を読み終えるか閉じた時に見せます。
type bufferedRows struct {
	typeMap *pgtype.Map
	fields  []pgconn.FieldDescription
	pending [][][]byte
	endTag  pgconn.CommandTag
	endErr  error

	current [][]byte
	tag     pgconn.CommandTag
	err     error
	closed  bool
}

// bufferedRow は、先頭の行だけを変換します。変換できても、後の行を読むときにエラーがあれば、それを返します。
type bufferedRow struct{ rows pgx.Rows }

// bufferRows は、src を最後まで読んで写します。行のバイト列と型の対応表は、次の文が使い回すので、共有しません。
func bufferRows(src pgx.Rows) *bufferedRows {
	r := &bufferedRows{typeMap: src.TypeMap().Copy(), fields: slices.Clone(src.FieldDescriptions())}
	for src.Next() {
		raw := src.RawValues()
		row := make([][]byte, len(raw))
		for i, v := range raw {
			row[i] = bytes.Clone(v)
		}
		r.pending = append(r.pending, row)
	}
	r.endTag, r.endErr = src.CommandTag(), src.Err()
	return r
}

func (r *bufferedRows) Close() {
	if r.closed {
		return
	}
	r.closed = true
	r.tag = r.endTag
	if r.err == nil {
		r.err = r.endErr
	}
	r.current, r.pending = nil, nil
}

func (r *bufferedRows) Err() error { return r.err }

func (r *bufferedRows) CommandTag() pgconn.CommandTag { return r.tag }

func (r *bufferedRows) FieldDescriptions() []pgconn.FieldDescription { return r.fields }

func (r *bufferedRows) Next() bool {
	if r.closed {
		return false
	}
	if len(r.pending) == 0 {
		r.Close()
		return false
	}
	r.current, r.pending = r.pending[0], r.pending[1:]
	return true
}

func (r *bufferedRows) Scan(dest ...any) error {
	if len(dest) == 1 && len(r.fields) == len(r.current) {
		if rs, ok := dest[0].(pgx.RowScanner); ok {
			return r.fail(rs.ScanRow(r))
		}
	}
	return r.fail(pgx.ScanRow(r.typeMap, r.fields, r.current, dest...))
}

func (r *bufferedRows) Values() ([]any, error) {
	if r.closed {
		return nil, errRowsClosed
	}
	if len(r.fields) != len(r.current) {
		return nil, r.fail(errNoCurrentRow)
	}
	values := make([]any, len(r.current))
	for i, raw := range r.current {
		if raw == nil {
			continue
		}
		v, err := r.decode(r.fields[i], raw)
		if err != nil {
			return nil, r.fail(err)
		}
		values[i] = v
	}
	return values, nil
}

func (r *bufferedRows) RawValues() [][]byte { return r.current }

func (r *bufferedRows) Conn() *pgx.Conn { return nil }

func (r *bufferedRows) TypeMap() *pgtype.Map { return r.typeMap }

func (r *bufferedRows) decode(fd pgconn.FieldDescription, raw []byte) (any, error) {
	if dt, ok := r.typeMap.TypeForOID(fd.DataTypeOID); ok {
		return dt.Codec.DecodeValue(r.typeMap, fd.DataTypeOID, fd.Format, raw)
	}
	switch fd.Format {
	case pgtype.TextFormatCode:
		return string(raw), nil
	case pgtype.BinaryFormatCode:
		return bytes.Clone(raw), nil
	default:
		return nil, errUnknownFormat
	}
}

func (r *bufferedRows) fail(err error) error {
	if err != nil && r.err == nil {
		r.err = err
		r.Close()
	}
	return err
}

func (r *bufferedRow) Scan(dest ...any) error {
	if err := r.rows.Err(); err != nil {
		return err
	}
	for _, d := range dest {
		if _, ok := d.(*pgtype.DriverBytes); ok {
			r.rows.Close()
			return errScanDriverRaw
		}
	}
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return pgx.ErrNoRows
	}
	_ = r.rows.Scan(dest...)
	r.rows.Close()
	return r.rows.Err()
}
