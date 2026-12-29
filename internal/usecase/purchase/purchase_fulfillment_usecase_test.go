package purchase

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domainpurchase "go-boilerplate/internal/domain/purchase"
	mock_purchase "go-boilerplate/internal/domain/purchase/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	mock_clock "go-boilerplate/internal/usecase/boundary/clock/mock"
	clocktestkit "go-boilerplate/internal/usecase/boundary/clock/testkit"
	mock_tx "go-boilerplate/internal/usecase/boundary/tx/mock"
	"go-boilerplate/internal/usecase/outbox"
	mock_outbox "go-boilerplate/internal/usecase/outbox/mock"
	"go-boilerplate/internal/usecase/purchase/event"
	"go-boilerplate/internal/usecase/testkit"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func Test_usecase_ShipPurchase(t *testing.T) {
	t.Parallel()

	purchaseID := uuidtestkit.NewTestFromSalt(t, "ship_uc_id")
	purchaseCode := "ship-uc-code"
	ownerID := uuidtestkit.NewTestFromSalt(t, "ship_uc_owner")
	shippedAt := time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC)

	// lockable は、repo.LockByCode が返す再構築済み購入を生成するローカルヘルパーです。
	lockable := func(t *testing.T, status domainpurchase.Status, paidAt, shipped *time.Time) *domainpurchase.Purchase {
		t.Helper()
		details := []domainpurchase.PurchaseDetail{
			domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "ship_uc_d1"), domainpurchase.PurchaseDetailAttributes{
				ProductID: uuidtestkit.NewTestFromSalt(t, "ship_uc_p1"),
				Quantity:  2,
				UnitPrice: mustPrice(t, "800"),
			}),
		}
		p, err := domainpurchase.Reconstruct(purchaseID, domainpurchase.Attributes{
			Code:           "ship-uc-code",
			UserID:         ownerID,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "ship_uc_status"),
			StatusCode:     status.Code(),
			SubtotalAmount: 160000,
			TaxAmount:      16000,
			ShippingFee:    500,
			TotalAmount:    176500,
			Details:        details,
			OrderedAt:      time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			PaidAt:         paidAt,
			CanceledAt:     nil,
			ShippedAt:      shipped,
			DeliveredAt:    nil,
		})
		require.NoError(t, err)
		return p
	}

	// paidLockable は、発送可能な支払い済み購入を返すローカルヘルパーです。
	paidLockable := func(t *testing.T) *domainpurchase.Purchase {
		t.Helper()
		paidAt := time.Date(2026, time.July, 25, 0, 0, 0, 0, time.UTC)
		return lockable(t, domainpurchase.StatusPaid, &paidAt, nil)
	}

	// shippedDetail は、発送後の再読込で返す詳細読み取りモデルを生成するローカルヘルパーです。
	shippedDetail := func(t *testing.T) *domainpurchase.Detail {
		t.Helper()
		return &domainpurchase.Detail{
			ID:             purchaseID,
			Code:           "ship-uc-code",
			UserID:         ownerID,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "ship_uc_shipped_status"),
			StatusCode:     domainpurchase.StatusShipped.Code(),
			StatusName:     "発送済み",
			SubtotalAmount: 160000,
			TaxAmount:      16000,
			ShippingFee:    500,
			TotalAmount:    176500,
			Details: []domainpurchase.PurchaseDetail{
				domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "ship_uc_d1"), domainpurchase.PurchaseDetailAttributes{
					ProductID: uuidtestkit.NewTestFromSalt(t, "ship_uc_p1"),
					Quantity:  2,
					UnitPrice: mustPrice(t, "800"),
				}),
			},
			OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			ShippedAt: &shippedAt,
		}
	}

	// newUC は、指定 mock を注入した usecase を生成するローカルヘルパーです。
	newUC := func(t *testing.T, repo *mock_purchase.MockRepository, emit *mock_outbox.MockEmitUsecase, authorizer *mock_authz.MockAuthorizer) *usecase {
		t.Helper()
		return &usecase{
			tracer: observability.NewNoopTracerFactory(t).Usecase(),
			txm:    testkit.NewMockTransactionManager(t),
			repo:   repo, emit: emit, authorizer: authorizer,
			clock: clocktestkit.NewMockClock(t, shippedAt),
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可→ロック→発送→emit→再読込を経て発送ビューを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			clk := mock_clock.NewMockClock(ctrl)
			gomock.InOrder(
				repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil),
				clk.EXPECT().Now().Return(shippedAt),
			)
			var written *time.Time
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, p *domainpurchase.Purchase) error {
					written = p.ShippedAt()
					return nil
				},
			)
			var emitted outbox.EmitInput
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in outbox.EmitInput) (uuid.UUID, error) {
					emitted = in
					return uuid.UUID{}, nil
				},
			)
			detail := shippedDetail(t)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(detail, nil)

			u := newUC(t, repo, emit, authorizer)
			u.clock = clk
			view, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.NoError(t, err)
			assert.Equal(t, detail.StatusID, view.StatusID)
			assert.Equal(t, "発送済み", view.StatusName)
			require.NotNil(t, view.ShippedAt)
			assert.Equal(t, shippedAt, *view.ShippedAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, &shippedAt, written)

			var payload struct {
				ShippedAt string `json:"shippedAt"`
			}
			require.NoError(t, json.Unmarshal(emitted.Payload, &payload))
			assert.Equal(t, shippedAt.Format(time.RFC3339Nano), payload.ShippedAt)
		})

		t.Run("購入の所有者と異なる認証主体でも発送でき所有権を問わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authn, err := auth.New("ship-uc-subject", "ship-uc-issuer", nil, nil)
			require.NoError(t, err)
			other, err := authn.WithUserID(uuidtestkit.NewTestFromSalt(t, "ship_uc_other"))
			require.NoError(t, err)

			authorizer.EXPECT().Authorize(gomock.Any(), other, gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil)
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(shippedDetail(t), nil)

			u := newUC(t, repo, emit, authorizer)
			view, err := u.ShipPurchase(context.Background(), other, purchaseCode)
			require.NoError(t, err)
			// 所有者は購入側の userID のまま（認証主体で上書きされない）。
			assert.Equal(t, ownerID, view.UserID)
		})

		t.Run("発送操作を所有者なしリソースとして認可する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			var capturedAction authz.Action
			var capturedResource *authz.Resource
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ *auth.Authn, action authz.Action, resource *authz.Resource) error {
					capturedAction = action
					capturedResource = resource
					return nil
				})
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil)
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(shippedDetail(t), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.NoError(t, err)
			assert.Equal(t, authz.ActionPurchaseShip, capturedAction)
			require.NotNil(t, capturedResource)
			assert.Equal(t, "purchase", capturedResource.Kind())
			assert.Nil(t, capturedResource.OwnerID())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("authnがnilの場合、ErrUnauthenticatedを返し認可を行わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), nil, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})

		t.Run("認可が拒否された場合、認可エラーを伝播しロックを行わない", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionPurchaseShip, authz.NewResource("purchase", nil)).
				Return(denied)

			u := newUC(t, repo, emit, authorizer)
			actual, err := u.ShipPurchase(context.Background(), authn, purchaseCode)
			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("二重発送（既に発送済み）の場合、ErrAlreadyShippedを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			paidAt := time.Date(2026, time.July, 25, 0, 0, 0, 0, time.UTC)
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).
				Return(lockable(t, domainpurchase.StatusShipped, &paidAt, &shippedAt), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, domainpurchase.ErrAlreadyShipped)
		})

		t.Run("不正遷移（未払い）の場合、ErrShipNotAllowedを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).
				Return(lockable(t, domainpurchase.StatusUnprocessed, nil, nil), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, domainpurchase.ErrShipNotAllowed)
		})

		t.Run("存在しない購入の場合、ErrNotFoundを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(nil, apperror.ErrNotFound)

			u := newUC(t, repo, emit, authorizer)
			u.clock = mock_clock.NewMockClock(ctrl)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("発送書き込みが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil)
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).Return(apperror.ErrConflict)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("outbox発行が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil)
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, apperror.ErrInternal)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("再読込が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(paidLockable(t), nil)
			repo.EXPECT().UpdateShipped(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(nil, apperror.ErrNotFound)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.ShipPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

//nolint:dupl // 発送/支払いの DTO 写像テストは対称で構造の重複は不可避
func Test_toShipPurchaseView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("詳細読み取りモデルを発送ビューへ写像する", func(t *testing.T) {
			t.Parallel()

			shippedAt := time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC)
			d := &domainpurchase.Detail{
				ID:             uuidtestkit.NewTestFromSalt(t, "tsv_id"),
				Code:           "tsv-code",
				UserID:         uuidtestkit.NewTestFromSalt(t, "tsv_user"),
				StatusID:       uuidtestkit.NewTestFromSalt(t, "tsv_status"),
				StatusCode:     domainpurchase.StatusShipped.Code(),
				StatusName:     "発送済み",
				SubtotalAmount: 160000,
				TaxAmount:      16000,
				ShippingFee:    500,
				TotalAmount:    176500,
				Details: []domainpurchase.PurchaseDetail{
					domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "tsv_d"), domainpurchase.PurchaseDetailAttributes{
						ProductID: uuidtestkit.NewTestFromSalt(t, "tsv_p"),
						Quantity:  2,
						UnitPrice: mustPrice(t, "800"),
					}),
				},
				OrderedAt: time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
				ShippedAt: &shippedAt,
			}

			view := toShipPurchaseView(d)
			assert.Equal(t, d.Code, view.Code)
			assert.Equal(t, d.UserID, view.UserID)
			assert.Equal(t, d.StatusID, view.StatusID)
			assert.Equal(t, d.StatusCode, view.StatusCode)
			assert.Equal(t, "発送済み", view.StatusName)
			assert.Equal(t, d.TotalAmount, view.TotalAmount)
			require.NotNil(t, view.ShippedAt)
			assert.Equal(t, shippedAt, *view.ShippedAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, d.Details[0].ProductID(), view.Details[0].ProductID)
			assert.True(t, d.Details[0].UnitPrice().Decimal().Equal(view.Details[0].UnitPrice))
		})

		t.Run("明細が無い場合、nil ではなく空の配列を返す", func(t *testing.T) {
			t.Parallel()

			view := toShipPurchaseView(&domainpurchase.Detail{})

			assert.Equal(t, []PurchaseDetailView{}, view.Details)
		})
	})
}

func Test_usecase_DeliverPurchase(t *testing.T) {
	t.Parallel()

	purchaseID := uuidtestkit.NewTestFromSalt(t, "dlv_uc_id")
	purchaseCode := "dlv-uc-code"
	ownerID := uuidtestkit.NewTestFromSalt(t, "dlv_uc_owner")
	paidAt := time.Date(2026, time.July, 25, 0, 0, 0, 0, time.UTC)
	shippedAt := time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC)
	deliveredAt := time.Date(2026, time.July, 28, 9, 0, 0, 0, time.UTC)

	// lockable は、repo.LockByCode が返す再構築済み購入を生成するローカルヘルパーです。
	lockable := func(t *testing.T, status domainpurchase.Status, paid, shipped, delivered *time.Time) *domainpurchase.Purchase {
		t.Helper()
		details := []domainpurchase.PurchaseDetail{
			domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "dlv_uc_d1"), domainpurchase.PurchaseDetailAttributes{
				ProductID: uuidtestkit.NewTestFromSalt(t, "dlv_uc_p1"),
				Quantity:  2,
				UnitPrice: mustPrice(t, "800"),
			}),
		}
		p, err := domainpurchase.Reconstruct(purchaseID, domainpurchase.Attributes{
			Code:           "dlv-uc-code",
			UserID:         ownerID,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "dlv_uc_status"),
			StatusCode:     status.Code(),
			SubtotalAmount: 160000,
			TaxAmount:      16000,
			ShippingFee:    500,
			TotalAmount:    176500,
			Details:        details,
			OrderedAt:      time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			PaidAt:         paid,
			CanceledAt:     nil,
			ShippedAt:      shipped,
			DeliveredAt:    delivered,
		})
		require.NoError(t, err)
		return p
	}

	// shippedLockable は、配達可能な発送済み購入を返すローカルヘルパーです。
	shippedLockable := func(t *testing.T) *domainpurchase.Purchase {
		t.Helper()
		return lockable(t, domainpurchase.StatusShipped, &paidAt, &shippedAt, nil)
	}

	// deliveredDetail は、配達完了後の再読込で返す詳細読み取りモデルを生成するローカルヘルパーです。
	deliveredDetail := func(t *testing.T) *domainpurchase.Detail {
		t.Helper()
		return &domainpurchase.Detail{
			ID:             purchaseID,
			Code:           "dlv-uc-code",
			UserID:         ownerID,
			StatusID:       uuidtestkit.NewTestFromSalt(t, "dlv_uc_delivered_status"),
			StatusCode:     domainpurchase.StatusDelivered.Code(),
			StatusName:     "配達済み",
			SubtotalAmount: 160000,
			TaxAmount:      16000,
			ShippingFee:    500,
			TotalAmount:    176500,
			Details: []domainpurchase.PurchaseDetail{
				domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "dlv_uc_d1"), domainpurchase.PurchaseDetailAttributes{
					ProductID: uuidtestkit.NewTestFromSalt(t, "dlv_uc_p1"),
					Quantity:  2,
					UnitPrice: mustPrice(t, "800"),
				}),
			},
			OrderedAt:   time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
			DeliveredAt: &deliveredAt,
		}
	}

	// newUC は、指定 mock を注入した usecase を生成するローカルヘルパーです。
	newUC := func(t *testing.T, repo *mock_purchase.MockRepository, emit *mock_outbox.MockEmitUsecase, authorizer *mock_authz.MockAuthorizer) *usecase {
		t.Helper()
		return &usecase{
			tracer: observability.NewNoopTracerFactory(t).Usecase(),
			txm:    testkit.NewMockTransactionManager(t),
			repo:   repo, emit: emit, authorizer: authorizer,
			clock: clocktestkit.NewMockClock(t, deliveredAt),
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("認可→ロック→配達→emit→再読込を経て配達ビューを返す", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			clk := mock_clock.NewMockClock(ctrl)
			gomock.InOrder(
				repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil),
				clk.EXPECT().Now().Return(deliveredAt),
			)
			var written *time.Time
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, p *domainpurchase.Purchase) error {
					written = p.DeliveredAt()
					return nil
				},
			)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			detail := deliveredDetail(t)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(detail, nil)

			u := newUC(t, repo, emit, authorizer)
			u.clock = clk
			view, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.NoError(t, err)
			assert.Equal(t, detail.StatusID, view.StatusID)
			assert.Equal(t, "配達済み", view.StatusName)
			require.NotNil(t, view.DeliveredAt)
			assert.Equal(t, deliveredAt, *view.DeliveredAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, &deliveredAt, written)
		})

		t.Run("配達完了イベントをpurchase.delivered.v1として同一tx内で発行する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			var captured outbox.EmitInput
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, in outbox.EmitInput) (uuid.UUID, error) {
					captured = in
					return uuid.UUID{}, nil
				})
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(deliveredDetail(t), nil)

			// 更新と emit が 1 つのトランザクションに収まることを、Do の呼び出し回数で固定する。
			singleTx := mock_tx.NewMockManager(ctrl)
			singleTx.EXPECT().Do(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
				func(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) },
			)

			u := newUC(t, repo, emit, authorizer)
			u.txm = singleTx
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.NoError(t, err)
			assert.Equal(t, event.TypeDelivered, captured.EventType)
			assert.Equal(t, aggregateType, captured.AggregateType)
			assert.Equal(t, purchaseID.String(), captured.AggregateID)

			var payload struct {
				PurchaseID  string `json:"purchaseId"`
				UserID      string `json:"userId"`
				StatusCode  int    `json:"statusCode"`
				DeliveredAt string `json:"deliveredAt"`
			}
			require.NoError(t, json.Unmarshal(captured.Payload, &payload))
			assert.Equal(t, purchaseID.String(), payload.PurchaseID)
			assert.Equal(t, domainpurchase.StatusDelivered.Code(), payload.StatusCode)
			assert.Equal(t, deliveredAt.Format(time.RFC3339Nano), payload.DeliveredAt)
		})

		t.Run("購入の所有者と異なる認証主体でも配達でき所有権を問わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authn, err := auth.New("dlv-uc-subject", "dlv-uc-issuer", nil, nil)
			require.NoError(t, err)
			other, err := authn.WithUserID(uuidtestkit.NewTestFromSalt(t, "dlv_uc_other"))
			require.NoError(t, err)

			authorizer.EXPECT().Authorize(gomock.Any(), other, gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(deliveredDetail(t), nil)

			u := newUC(t, repo, emit, authorizer)
			view, err := u.DeliverPurchase(context.Background(), other, purchaseCode)
			require.NoError(t, err)
			// 所有者は購入側の userID のまま（認証主体で上書きされない）。
			assert.Equal(t, ownerID, view.UserID)
		})

		t.Run("配達完了操作を所有者なしリソースとして認可する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			var capturedAction authz.Action
			var capturedResource *authz.Resource
			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ *auth.Authn, action authz.Action, resource *authz.Resource) error {
					capturedAction = action
					capturedResource = resource
					return nil
				})
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(deliveredDetail(t), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.NoError(t, err)
			assert.Equal(t, authz.ActionPurchaseDeliver, capturedAction)
			require.NotNil(t, capturedResource)
			assert.Equal(t, "purchase", capturedResource.Kind())
			assert.Nil(t, capturedResource.OwnerID())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("authnがnilの場合、ErrUnauthenticatedを返し認可を行わない", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), nil, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrUnauthenticated)
		})

		t.Run("認可が拒否された場合、認可エラーを伝播しロックを行わない", func(t *testing.T) {
			t.Parallel()

			authn := newTestAuthn(t)
			denied := xerrors.Wrap(authz.ErrForbidden, "denied")
			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().
				Authorize(gomock.Any(), authn, authz.ActionPurchaseDeliver, authz.NewResource("purchase", nil)).
				Return(denied)

			u := newUC(t, repo, emit, authorizer)
			actual, err := u.DeliverPurchase(context.Background(), authn, purchaseCode)
			require.ErrorIs(t, err, denied)
			assert.Empty(t, actual)
		})

		t.Run("二重配達（既に配達済み）の場合、ErrAlreadyDeliveredを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).
				Return(lockable(t, domainpurchase.StatusDelivered, &paidAt, &shippedAt, &deliveredAt), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, domainpurchase.ErrAlreadyDelivered)
		})

		t.Run("不正遷移（未発送の支払い済み）の場合、ErrDeliverNotAllowedを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).
				Return(lockable(t, domainpurchase.StatusPaid, &paidAt, nil, nil), nil)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, domainpurchase.ErrDeliverNotAllowed)
		})

		t.Run("存在しない購入の場合、ErrNotFoundを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(nil, apperror.ErrNotFound)

			u := newUC(t, repo, emit, authorizer)
			u.clock = mock_clock.NewMockClock(ctrl)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})

		t.Run("配達書き込みが失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(apperror.ErrConflict)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrConflict)
		})

		t.Run("outbox発行が失敗した場合はtxを中断しエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, apperror.ErrInternal)
			// FindDetailByID を EXPECT しないことで、emit 失敗時に tx 関数が即座に中断する
			// （＝ランナーがロールバックする）ことを担保する。

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("再読込が失敗した場合はエラーを伝播する", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			repo := mock_purchase.NewMockRepository(ctrl)
			emit := mock_outbox.NewMockEmitUsecase(ctrl)
			authorizer := mock_authz.NewMockAuthorizer(ctrl)

			authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			repo.EXPECT().LockByCode(gomock.Any(), purchaseCode).Return(shippedLockable(t), nil)
			repo.EXPECT().UpdateDelivered(gomock.Any(), gomock.Any()).Return(nil)
			emit.EXPECT().Emit(gomock.Any(), gomock.Any()).Return(uuid.UUID{}, nil)
			repo.EXPECT().FindDetailByID(gomock.Any(), purchaseID).Return(nil, apperror.ErrNotFound)

			u := newUC(t, repo, emit, authorizer)
			_, err := u.DeliverPurchase(context.Background(), &auth.Authn{}, purchaseCode)
			require.ErrorIs(t, err, apperror.ErrNotFound)
		})
	})
}

//nolint:dupl // 配達/発送の DTO 写像テストは対称で構造の重複は不可避
func Test_toDeliverPurchaseView(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("詳細読み取りモデルを配達ビューへ写像する", func(t *testing.T) {
			t.Parallel()

			deliveredAt := time.Date(2026, time.July, 28, 9, 0, 0, 0, time.UTC)
			d := &domainpurchase.Detail{
				ID:             uuidtestkit.NewTestFromSalt(t, "tdv_id"),
				Code:           "tdv-code",
				UserID:         uuidtestkit.NewTestFromSalt(t, "tdv_user"),
				StatusID:       uuidtestkit.NewTestFromSalt(t, "tdv_status"),
				StatusCode:     domainpurchase.StatusDelivered.Code(),
				StatusName:     "配達済み",
				SubtotalAmount: 160000,
				TaxAmount:      16000,
				ShippingFee:    500,
				TotalAmount:    176500,
				Details: []domainpurchase.PurchaseDetail{
					domainpurchase.NewPurchaseDetail(uuidtestkit.NewTestFromSalt(t, "tdv_d"), domainpurchase.PurchaseDetailAttributes{
						ProductID: uuidtestkit.NewTestFromSalt(t, "tdv_p"),
						Quantity:  2,
						UnitPrice: mustPrice(t, "800"),
					}),
				},
				OrderedAt:   time.Date(2026, time.July, 23, 0, 0, 0, 0, time.UTC),
				DeliveredAt: &deliveredAt,
			}

			view := toDeliverPurchaseView(d)
			assert.Equal(t, d.Code, view.Code)
			assert.Equal(t, d.UserID, view.UserID)
			assert.Equal(t, d.StatusID, view.StatusID)
			assert.Equal(t, d.StatusCode, view.StatusCode)
			assert.Equal(t, "配達済み", view.StatusName)
			assert.Equal(t, d.TotalAmount, view.TotalAmount)
			require.NotNil(t, view.DeliveredAt)
			assert.Equal(t, deliveredAt, *view.DeliveredAt)
			require.Len(t, view.Details, 1)
			assert.Equal(t, d.Details[0].ProductID(), view.Details[0].ProductID)
			assert.True(t, d.Details[0].UnitPrice().Decimal().Equal(view.Details[0].UnitPrice))
		})

		t.Run("明細が無い場合、nil ではなく空の配列を返す", func(t *testing.T) {
			t.Parallel()

			view := toDeliverPurchaseView(&domainpurchase.Detail{})

			assert.Equal(t, []PurchaseDetailView{}, view.Details)
		})
	})
}
