//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

// Package command は、退会済みユーザーの物理削除の書き込み操作（CommandService）のインターフェースを
// 定義します（ADR-0034 (lightweight-cqrs)）。
package command

import (
	"context"

	"go-boilerplate/pkg/uuid"
)

// CommandService は、退会済みユーザーの物理削除を定義します。
type CommandService interface {
	// PurgeWithdrawnUsers は、指定した ID のうち退会済みのユーザーを従属データごと物理削除し、削除したユーザーの件数を返します。
	// 退会していないユーザーは従属データを含めて削除されないため、返る件数が ids の件数を下回ることがあります。
	// ids が空の場合は何も削除せず 0 を返します。
	// 呼び出し側のトランザクションの中で呼びます。外で呼ぶと、途中で失敗したときに従属データだけが失われます。
	PurgeWithdrawnUsers(ctx context.Context, ids []uuid.UUID) (int64, error)
}
