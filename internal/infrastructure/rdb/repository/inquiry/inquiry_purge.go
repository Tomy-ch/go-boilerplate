package inquiry

import (
	"context"

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/query"
	"go-boilerplate/internal/infrastructure/rdb/daoexpr"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/pgerror"
	"go-boilerplate/pkg/uuid"
)

// FindUserIDsWithInquiries は、候補のうち問い合わせを開始したか、メッセージを送ったユーザーの ID を返します。
func (r *repository) FindUserIDsWithInquiries(ctx context.Context, userIDs []uuid.UUID) ([]uuid.UUID, error) {
	ctx, endSpan := r.tracer.Start(ctx)
	defer endSpan()

	q := query.Use(driver.Gorm(ctx, r.db))
	ids := make([]uuid.UUID, 0)
	err := q.Inquiry.WithContext(driver.WithQueryName(ctx, "inquiry.find_user_ids_with_inquiries")).
		Select(q.Inquiry.UserID).
		Where(daoexpr.EqAny(q.Inquiry.UserID, userIDs)).
		Clauses(daoexpr.Union(q.InquiryMessage.WithContext(ctx).
			Select(q.InquiryMessage.AuthorSubjectID).
			Where(daoexpr.EqAny(q.InquiryMessage.AuthorSubjectID, userIDs)))).
		Scan(&ids)
	if err != nil {
		return nil, pgerror.NormalizeError(err)
	}
	return ids, nil
}
