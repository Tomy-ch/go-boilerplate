// Package daoexpr は、GORM Gen の DAO に無い PostgreSQL の条件を、列と値の型を決めた関数で提供します。
package daoexpr

import (
	"database/sql/driver"

	"go-boilerplate/pkg/decimal"

	"gorm.io/gen/field"
)

const (
	ilikeAnySQL = "? ILIKE ANY(?::TEXT[])"
	eqAnySQL    = "? = ANY(?)"
	notEqAllSQL = "? <> ALL(?)"

	sumBigintSQL  = "COALESCE(SUM(?), 0)::BIGINT"
	sumProductSQL = "COALESCE(SUM(? * ?), 0)::NUMERIC"
)

// inlined は、引数にせず、SQL の文字列に直接書く値の型です。定数であることは、DAO の検査が確かめます。
type inlined string

// array は、並びを要素ごとに開かず、1 つの引数として渡します。
type array[T any] []T

// Value は、並びをそのまま返します。database/sql の値の型ではないので、pgx の接続でだけ使えます。
func (a array[T]) Value() (driver.Value, error) {
	return []T(a), nil
}

// ILikeAny は、column が patterns のどれかに、大文字と小文字を区別せずに一致する条件を返します。
// patterns は LIKE のパターンで、文字どおりに探す語は、LIKE の記号をエスケープしてから渡します。
// patterns が空か nil のときは、どの行にも一致しません。
func ILikeAny(column field.String, patterns []string) field.Expr {
	return field.NewUnsafeFieldRaw(ilikeAnySQL, column.RawExpr(), array[string](patterns))
}

// EqAny は、column が values のどれかに等しい条件を返します。values は、個数によらず 1 つの引数で送ります。
// values が空か nil のときは、どの行にも一致しません。column が NULL の行にも一致しません。
func EqAny[T any](column interface {
	field.Expr
	Eq(value T) field.Expr
}, values []T,
) field.Expr {
	return field.NewUnsafeFieldRaw(eqAnySQL, column.RawExpr(), array[T](values))
}

// EqConst は、column が value に等しい条件を返します。value は引数にせず SQL に直接書くので、
// 英小文字と _ だけの、空でない定数にします。column が NULL の行には一致しません。
func EqConst(column field.String, value inlined) field.Expr {
	return field.NewUnsafeFieldRaw("? = '"+string(value)+"'", column.RawExpr())
}

// NotEqConst は、column が value と異なる条件を返します。値の決まりと NULL の扱いは [EqConst] と同じです。
func NotEqConst(column field.String, value inlined) field.Expr {
	return field.NewUnsafeFieldRaw("? <> '"+string(value)+"'", column.RawExpr())
}

// NotEqAll は、column が values のどれとも異なる条件を返します。values は、個数によらず 1 つの引数で送ります。
// values が空なら、column が NULL の行も含めて、すべての行に一致します。nil なら、どの行にも一致しません。
// values が空でなければ、column が NULL の行には一致しません。
func NotEqAll[T any](column interface {
	field.Expr
	Eq(value T) field.Expr
}, values []T,
) field.Expr {
	return field.NewUnsafeFieldRaw(notEqAllSQL, column.RawExpr(), array[T](values))
}

// SumBigint は、column の合計を返します。行が無ければ 0 です。int64 に収まらない合計は、PostgreSQL がエラーにします。
func SumBigint(column field.Int64) field.Field {
	return field.NewUnsafeFieldRaw(sumBigintSQL, column.RawExpr())
}

// SumProduct は、行ごとの amount と quantity の積を、丸めずに合計して返します。行が無ければ 0 です。
func SumProduct(amount field.ValuerNumber[decimal.Decimal], quantity field.Int32) field.Field {
	return field.NewUnsafeFieldRaw(sumProductSQL, amount.RawExpr(), quantity.RawExpr())
}

// ValueOrNull は、value が nil なら column を NULL に、そうでなければ value の指す値にする代入を返します。
func ValueOrNull[T any](column interface {
	Value(value T) field.AssignExpr
	Null() field.AssignExpr
}, value *T,
) field.AssignExpr {
	if value == nil {
		return column.Null()
	}
	return column.Value(*value)
}
