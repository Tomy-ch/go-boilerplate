//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE
package auth

import (
	"context"

	"go-boilerplate/pkg/uuid"
)

// SubjectFinder は、内部ユーザーに結び付いた認証主体（token の sub）を引くインターフェースです。
type SubjectFinder interface {
	// FindSubjectsByUserID は、userID に結び付いた subject を、issuer を問わず重複なしで返します。
	// 退会済みの利用者の分も返します。結び付きが無い場合は空を返します。
	FindSubjectsByUserID(ctx context.Context, userID uuid.UUID) ([]string, error)
}
