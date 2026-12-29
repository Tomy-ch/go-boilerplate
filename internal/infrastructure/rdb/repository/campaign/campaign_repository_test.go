package campaign

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domaincampaign "go-boilerplate/internal/domain/campaign"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/app/model"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/pkg/decimal"
	"go-boilerplate/pkg/safecast"
	"go-boilerplate/pkg/uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 既存 seed の利用者・カテゴリ・キャンペーン（database/seed）。
const (
	seedAliceUserID  = "0b393ac1-b8a2-4f69-8972-de680aeb0a95"
	seedBobUserID    = "090f5b51-37ac-4413-b326-1709ae4661f4"
	seedCategoryID   = "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2"
	seedCampaignID   = "0193a1c0-0002-7000-8000-000000000001"
	seedCampaignCode = "WELCOME-2026"
)

func mustParse(t *testing.T, s string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(s)
	require.NoError(t, err)

	return id
}

func newID(t *testing.T) uuid.UUID {
	t.Helper()
	id, err := uuid.New()
	require.NoError(t, err)

	return id
}

// newTestCampaign は、指定したコードを持つキャンペーンを組み立てます。
func newTestCampaign(t *testing.T, code string, mutate func(*domaincampaign.TemplateAttributes)) *domaincampaign.Campaign {
	t.Helper()

	campaignCode, err := domaincampaign.NewCode(code)
	require.NoError(t, err)

	value, err := decimal.Parse("0.10")
	require.NoError(t, err)
	attrs := domaincampaign.TemplateAttributes{
		DiscountKindName: "rate",
		DiscountValue:    value,
		ScopeKindName:    "all",
		ExpiresAt:        time.Now().UTC().Add(90 * 24 * time.Hour).Truncate(time.Microsecond),
	}
	if mutate != nil {
		mutate(&attrs)
	}
	template, err := domaincampaign.NewTemplate(attrs)
	require.NoError(t, err)

	startsAt := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Microsecond)
	c, err := domaincampaign.New(newID(t), domaincampaign.Attributes{
		Code:         campaignCode,
		Template:     template,
		StartsAt:     startsAt,
		EndsAt:       startsAt.Add(30 * 24 * time.Hour),
		TotalLimit:   10,
		PerUserLimit: 2,
	})
	require.NoError(t, err)

	return c
}

func TestNew(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("依存を注入したリポジトリ実装を生成する", func(t *testing.T) {
			t.Parallel()

			testDB := testkit.NewTestDB(t)

			repo, ok := New(testDB, observability.NewNoopTracerFactory(t)).(*repository)
			require.True(t, ok)
			assert.Equal(t, testDB, repo.db)
			assert.NotNil(t, repo.tracer)
		})
	})
}

func Test_repository_Create(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("条件を持たないキャンペーンを往復させる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaign(t, "CREATE-PLAIN", nil)

				require.NoError(t, repo.Create(ctx, want))

				got, err := repo.LockByCode(ctx, want.Code())
				require.NoError(t, err)
				assert.Equal(t, want.ID(), got.ID())
				assert.Equal(t, want.Code(), got.Code())
				assert.Equal(t, "rate", got.Template().DiscountKindName())
				assert.Equal(t, "all", got.Template().ScopeKindName())
				assert.Nil(t, got.Template().DiscountMaxAmount())
				assert.Nil(t, got.Template().MinPurchaseAmount())
				assert.Nil(t, got.Template().UsableFrom())
				assert.Equal(t, want.TotalLimit(), got.TotalLimit())
				assert.Equal(t, want.PerUserLimit(), got.PerUserLimit())
				assert.Zero(t, got.IssuedCount())
				assert.False(t, got.IsSuspended())
			})
		})

		t.Run("条件を持つキャンペーンは条件も往復させる", func(t *testing.T) {
			t.Parallel()

			maxAmount := int64(2000)
			minPurchase := int64(5000)
			targetID := mustParse(t, seedCategoryID)

			txm.WithinTx(func(ctx context.Context) {
				usableFrom := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond)
				want := newTestCampaign(t, "CREATE-COND", func(a *domaincampaign.TemplateAttributes) {
					a.DiscountMaxAmount = &maxAmount
					a.MinPurchaseAmount = &minPurchase
					a.UsableFrom = &usableFrom
					a.ScopeKindName = "category"
					a.ScopeTargetID = &targetID
				})

				require.NoError(t, repo.Create(ctx, want))

				got, err := repo.LockByCode(ctx, want.Code())
				require.NoError(t, err)
				assert.True(t, want.Template().DiscountValue().Equal(got.Template().DiscountValue()))
				require.NotNil(t, got.Template().DiscountMaxAmount())
				assert.Equal(t, maxAmount, *got.Template().DiscountMaxAmount())
				require.NotNil(t, got.Template().MinPurchaseAmount())
				assert.Equal(t, minPurchase, *got.Template().MinPurchaseAmount())
				require.NotNil(t, got.Template().UsableFrom())
				assert.WithinDuration(t, usableFrom, *got.Template().UsableFrom(), time.Millisecond)
				assert.Equal(t, "category", got.Template().ScopeKindName())
				require.NotNil(t, got.Template().ScopeTargetID())
				assert.Equal(t, targetID, *got.Template().ScopeTargetID())
			})
		})

		t.Run("渡した値を対応する列へ書き、停止日時はNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				_, err := drv.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'")
				require.NoError(t, err)
				maxAmount, minPurchase, targetID := int64(2000), int64(5000), mustParse(t, seedCategoryID)
				usableFrom := time.Date(2099, time.February, 2, 0, 0, 0, 0, time.UTC)
				base := newTestCampaign(t, "CREATE-COLUMNS", func(a *domaincampaign.TemplateAttributes) {
					a.DiscountMaxAmount = &maxAmount
					a.MinPurchaseAmount = &minPurchase
					a.UsableFrom = &usableFrom
					a.ScopeKindName = "category"
					a.ScopeTargetID = &targetID
					a.ExpiresAt = time.Date(2099, time.May, 5, 0, 0, 0, 123456000, time.UTC)
				})
				want, err := domaincampaign.Reconstruct(base.ID(), domaincampaign.Attributes{
					Code:         base.Code(),
					Template:     base.Template(),
					StartsAt:     time.Date(2099, time.January, 1, 0, 0, 0, 0, time.UTC),
					EndsAt:       time.Date(2099, time.March, 3, 0, 0, 0, 0, time.UTC),
					TotalLimit:   10,
					PerUserLimit: 2,
				}, 3, nil)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, want))

				assert.JSONEq(t, `{
					"id": "`+want.ID().String()+`",
					"code": "CREATE-COLUMNS",
					"discount_kind": "rate",
					"discount_value": 0.1,
					"discount_max_amount": 2000,
					"scope_kind": "category",
					"scope_target_id": "5dd52d84-78eb-4a52-ba0b-2e11c95c2af2",
					"coupon_min_purchase_amount": 5000,
					"coupon_usable_from": "2099-02-02T00:00:00+00:00",
					"coupon_expires_at": "2099-05-05T00:00:00.123456+00:00",
					"starts_at": "2099-01-01T00:00:00+00:00",
					"ends_at": "2099-03-03T00:00:00+00:00",
					"total_limit": 10,
					"per_user_limit": 2,
					"issued_count": 3,
					"suspended_at": null
				}`, campaignRowJSON(ctx, t, drv, want.ID(), "created_at", "updated_at"))
			})
		})

		t.Run("全体に配る定額のキャンペーンは、定額の種別と金額を書き、条件と対象はNULLにする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaign(t, "CREATE-FLAT", func(a *domaincampaign.TemplateAttributes) {
					a.DiscountKindName = "flat"
					a.DiscountValue = decimal.FromInt(500)
				})

				require.NoError(t, repo.Create(ctx, want))

				assert.JSONEq(t, `{
					"id": "`+want.ID().String()+`",
					"code": "CREATE-FLAT",
					"discount_kind": "flat",
					"discount_value": 500,
					"discount_max_amount": null,
					"scope_kind": "all",
					"scope_target_id": null,
					"coupon_min_purchase_amount": null,
					"coupon_usable_from": null,
					"total_limit": 10,
					"per_user_limit": 2,
					"issued_count": 0,
					"suspended_at": null
				}`, campaignRowJSON(ctx, t, driver.New(ctx, testDB), want.ID(),
					"coupon_expires_at", "starts_at", "ends_at", "created_at", "updated_at"))
			})
		})

		t.Run("発行済み枚数は集約の値を書き、停止日時は空のまま登録する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				base := newTestCampaign(t, "CREATE-ISSUED", nil)
				want, err := domaincampaign.Reconstruct(base.ID(), domaincampaign.Attributes{
					Code:         base.Code(),
					Template:     base.Template(),
					StartsAt:     base.StartsAt(),
					EndsAt:       base.EndsAt(),
					TotalLimit:   base.TotalLimit(),
					PerUserLimit: base.PerUserLimit(),
				}, 3, nil)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, want))

				var (
					issuedCount int
					suspendedAt *time.Time
					stamped     bool
				)
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx,
					"SELECT issued_count, suspended_at, created_at = NOW() AND updated_at = NOW() FROM campaigns WHERE id = $1", want.ID(),
				).Scan(&issuedCount, &suspendedAt, &stamped))
				assert.Equal(t, 3, issuedCount)
				assert.Nil(t, suspendedAt)
				assert.True(t, stamped)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じコードのキャンペーンが既にある場合、Conflictを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "CREATE-DUP", nil)))

				require.ErrorIs(t, repo.Create(ctx, newTestCampaign(t, "CREATE-DUP", nil)), apperror.ErrConflict)
			})
		})

		t.Run("総枚数上限がint32に収まらない場合、書き込まずにErrOverflowを返す", func(t *testing.T) {
			t.Parallel()

			// ドメインは上限が正であることしか検証しないため、ここが最後の防御になる。
			txm.WithinTx(func(ctx context.Context) {
				before, err := repo.CountAll(ctx)
				require.NoError(t, err)

				require.ErrorIs(t, repo.Create(ctx, newOverflowingCampaign(t, math.MaxInt32+1, 2)), safecast.ErrOverflow)

				after, err := repo.CountAll(ctx)
				require.NoError(t, err)
				assert.Equal(t, before, after)
			})
		})
	})
}

func Test_repository_LockByCode(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止済みでも取得できる", func(t *testing.T) {
			t.Parallel()

			// 絞り込みを SQL に置かないため、「不在」と「対象外」が同じ 0 行に潰れない。
			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaign(t, "LOCK-CODE-ANY", nil)
				require.NoError(t, repo.Create(ctx, want))
				require.NoError(t, repo.UpdateSuspended(ctx, want.ID(), time.Now().UTC()))

				got, err := repo.LockByCode(ctx, want.Code())

				require.NoError(t, err)
				assert.True(t, got.IsSuspended())
			})
		})

		t.Run("配布の開始前でも取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaignStartingAt(t, "LOCK-CODE-BEFORE", time.Now().UTC().Add(24*time.Hour))
				require.NoError(t, repo.Create(ctx, want))

				got, err := repo.LockByCode(ctx, want.Code())

				require.NoError(t, err)
				assert.Equal(t, want.ID(), got.ID())
			})
		})

		t.Run("配布の終了後でも取得できる", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaignStartingAt(t, "LOCK-CODE-AFTER", time.Now().UTC().Add(-60*24*time.Hour))
				require.NoError(t, repo.Create(ctx, want))

				got, err := repo.LockByCode(ctx, want.Code())

				require.NoError(t, err)
				assert.Equal(t, want.ID(), got.ID())
			})
		})

		t.Run("取得した行をトランザクションの終わりまでロックする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				code, err := domaincampaign.NewCode(seedCampaignCode)
				require.NoError(t, err)

				_, err = repo.LockByCode(ctx, code)

				require.NoError(t, err)
				requireRowLocked(ctx, t, testDB, mustParse(t, seedCampaignID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("該当するコードが無い場合、NotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				code, err := domaincampaign.NewCode("NOSUCHCODE-0001")
				require.NoError(t, err)

				_, err = repo.LockByCode(ctx, code)

				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}

func Test_repository_LockByID(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("IDからキャンペーンを取得する", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				want := newTestCampaign(t, "LOCK-BY-ID", nil)
				require.NoError(t, repo.Create(ctx, want))

				got, err := repo.LockByID(ctx, want.ID())

				require.NoError(t, err)
				assert.Equal(t, want.Code(), got.Code())
			})
		})

		t.Run("取得した行をトランザクションの終わりまでロックする", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.LockByID(ctx, mustParse(t, seedCampaignID))

				require.NoError(t, err)
				requireRowLocked(ctx, t, testDB, mustParse(t, seedCampaignID))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("該当するIDが無い場合、NotFoundを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				_, err := repo.LockByID(ctx, newID(t))

				require.ErrorIs(t, err, apperror.ErrNotFound)
			})
		})
	})
}

func Test_repository_RecordClaim(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("発行済み枚数の加算と受け取り記録の挿入をまとめて行う", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "CLAIM-RECORD", nil)
				require.NoError(t, repo.Create(ctx, c))
				couponID := insertTestCoupon(ctx, t, testDB)

				record, err := c.Claim(newClaimParams(t, couponID, 0))
				require.NoError(t, err)

				require.NoError(t, repo.RecordClaim(ctx, record))

				got, err := repo.LockByID(ctx, c.ID())
				require.NoError(t, err)
				assert.Equal(t, 1, got.IssuedCount())

				count, err := repo.CountClaims(ctx, domaincampaign.ClaimCountParams{
					CampaignID: c.ID(),
					UserID:     mustParse(t, seedAliceUserID),
				})
				require.NoError(t, err)
				assert.Equal(t, 1, count)
			})
		})

		t.Run("受け取り記録の値をそのまま書き、対象のキャンペーンの枚数と更新日時だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				c := newTestCampaign(t, "CLAIM-VALUES", nil)
				other := newTestCampaign(t, "CLAIM-OTHER", nil)
				require.NoError(t, repo.Create(ctx, c))
				require.NoError(t, repo.Create(ctx, other))
				setIssuedCount(ctx, t, testDB, c.ID(), 3)
				ageCampaign(ctx, t, drv, c.ID())
				before := campaignRowJSON(ctx, t, drv, c.ID(), "issued_count", "updated_at")
				otherBefore := campaignRowJSON(ctx, t, drv, other.ID())
				params := newClaimParams(t, insertTestCoupon(ctx, t, testDB), 0)
				params.ClaimedAt = c.StartsAt().Add(time.Hour)
				record, err := c.Claim(params)
				require.NoError(t, err)

				require.NoError(t, repo.RecordClaim(ctx, record))

				var (
					campaignID, userID, couponID uuid.UUID
					claimedAt                    time.Time
					stamped                      bool
				)
				require.NoError(t, drv.QueryRow(ctx,
					"SELECT campaign_id, user_id, coupon_id, claimed_at, created_at = NOW() AND updated_at = NOW() "+
						"FROM campaign_claims WHERE id = $1", record.ID(),
				).Scan(&campaignID, &userID, &couponID, &claimedAt, &stamped))
				assert.True(t, stamped)
				assert.Equal(t, c.ID(), campaignID)
				assert.Equal(t, params.UserID, userID)
				assert.Equal(t, params.CouponID, couponID)
				assert.WithinDuration(t, params.ClaimedAt, claimedAt, 0)
				assert.True(t, campaignUpdatedNow(ctx, t, drv, c.ID()))
				assert.JSONEq(t, before, campaignRowJSON(ctx, t, drv, c.ID(), "issued_count", "updated_at"))
				got, err := repo.LockByID(ctx, c.ID())
				require.NoError(t, err)
				assert.Equal(t, 4, got.IssuedCount())
				assert.JSONEq(t, otherBefore, campaignRowJSON(ctx, t, drv, other.ID()))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			record, err := newTestCampaign(t, "CLAIM-CANCELED", nil).Claim(newClaimParams(t, newID(t), 0))
			require.NoError(t, err)

			require.ErrorIs(t, repo.RecordClaim(ctx, record), apperror.ErrCanceled)
		})

		t.Run("在籍しない受給者の外部キー違反はErrInvalidArgumentへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			// RecordClaim は 2 回書き込む。2 本目（受け取り記録の挿入）の制約違反が
			// 正規化されることを、1 本目の業務エラーとは別に押さえる。
			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "CLAIM-FK", nil)
				require.NoError(t, repo.Create(ctx, c))
				couponID := insertTestCoupon(ctx, t, testDB)

				params := newClaimParams(t, couponID, 0)
				params.UserID = newID(t) // 存在しない利用者
				record, err := c.Claim(params)
				require.NoError(t, err)

				require.ErrorIs(t, repo.RecordClaim(ctx, record), apperror.ErrInvalidArgument)
			})
		})

		t.Run("総枚数上限が既に埋まっている場合、ErrIssuedConcurrentlyを返す", func(t *testing.T) {
			t.Parallel()

			// 行ロックを取らずに呼ばれた場合に備える二重防御が働くことを固定する。
			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "CLAIM-FULL", nil)
				require.NoError(t, repo.Create(ctx, c))
				setIssuedCount(ctx, t, testDB, c.ID(), c.TotalLimit())
				couponID := insertTestCoupon(ctx, t, testDB)

				record, err := c.Claim(newClaimParams(t, couponID, 0))
				require.NoError(t, err)

				require.ErrorIs(t, repo.RecordClaim(ctx, record), domaincampaign.ErrIssuedConcurrently)
			})
		})

		t.Run("総枚数上限が既に埋まっている場合、受け取り記録も枚数も変えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "CLAIM-FULL-KEEP", nil)
				require.NoError(t, repo.Create(ctx, c))
				setIssuedCount(ctx, t, testDB, c.ID(), c.TotalLimit())
				record, err := c.Claim(newClaimParams(t, insertTestCoupon(ctx, t, testDB), 0))
				require.NoError(t, err)

				require.ErrorIs(t, repo.RecordClaim(ctx, record), domaincampaign.ErrIssuedConcurrently)

				const query = "SELECT (SELECT COUNT(*) FROM campaign_claims WHERE campaign_id = c.id), c.issued_count " +
					"FROM campaigns AS c WHERE c.id = $1"
				var claims, issuedCount int
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx, query, c.ID()).Scan(&claims, &issuedCount))
				assert.Zero(t, claims)
				assert.Equal(t, c.TotalLimit(), issuedCount)
			})
		})
	})
}

func Test_repository_CountClaims(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("受け取ったことが無い場合は0を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "COUNT-CLAIMS-0", nil)
				require.NoError(t, repo.Create(ctx, c))

				got, err := repo.CountClaims(ctx, domaincampaign.ClaimCountParams{
					CampaignID: c.ID(),
					UserID:     mustParse(t, seedAliceUserID),
				})

				require.NoError(t, err)
				assert.Zero(t, got)
			})
		})

		t.Run("ほかのキャンペーンとほかの利用者の受け取りは数えない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				target := newTestCampaign(t, "COUNT-CLAIMS-A", nil)
				other := newTestCampaign(t, "COUNT-CLAIMS-B", nil)
				require.NoError(t, repo.Create(ctx, target))
				require.NoError(t, repo.Create(ctx, other))
				claim := func(c *domaincampaign.Campaign, userID string, claimedByUser int) {
					params := newClaimParams(t, insertTestCoupon(ctx, t, testDB), claimedByUser)
					params.UserID = mustParse(t, userID)
					record, err := c.Claim(params)
					require.NoError(t, err)
					require.NoError(t, repo.RecordClaim(ctx, record))
				}
				claim(target, seedAliceUserID, 0)
				claim(target, seedAliceUserID, 1)
				claim(target, seedBobUserID, 0)
				claim(other, seedAliceUserID, 0)

				got, err := repo.CountClaims(ctx, domaincampaign.ClaimCountParams{
					CampaignID: target.ID(),
					UserID:     mustParse(t, seedAliceUserID),
				})

				require.NoError(t, err)
				assert.Equal(t, 2, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := repo.CountClaims(ctx, domaincampaign.ClaimCountParams{
				CampaignID: newID(t),
				UserID:     mustParse(t, seedAliceUserID),
			})

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

func Test_repository_UpdateSuspended(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("停止日時を刻む", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "SUSPEND-ONCE", nil)
				require.NoError(t, repo.Create(ctx, c))
				suspendedAt := time.Now().UTC().Truncate(time.Microsecond)

				require.NoError(t, repo.UpdateSuspended(ctx, c.ID(), suspendedAt))

				got, err := repo.LockByID(ctx, c.ID())
				require.NoError(t, err)
				require.NotNil(t, got.SuspendedAt())
				assert.WithinDuration(t, suspendedAt, *got.SuspendedAt(), time.Millisecond)
			})
		})

		t.Run("対象のキャンペーンの停止日時と更新日時だけを変える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				drv := driver.New(ctx, testDB)
				c := newTestCampaign(t, "SUSPEND-ONLY", nil)
				other := newTestCampaign(t, "SUSPEND-OTHER", nil)
				require.NoError(t, repo.Create(ctx, c))
				require.NoError(t, repo.Create(ctx, other))
				ageCampaign(ctx, t, drv, c.ID())
				before := campaignRowJSON(ctx, t, drv, c.ID(), "suspended_at", "updated_at")
				otherBefore := campaignRowJSON(ctx, t, drv, other.ID())

				require.NoError(t, repo.UpdateSuspended(ctx, c.ID(), time.Date(2026, time.September, 6, 0, 0, 0, 0, time.UTC)))

				assert.True(t, campaignUpdatedNow(ctx, t, drv, c.ID()))
				assert.JSONEq(t, before, campaignRowJSON(ctx, t, drv, c.ID(), "suspended_at", "updated_at"))
				assert.JSONEq(t, otherBefore, campaignRowJSON(ctx, t, drv, other.ID()))
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			require.ErrorIs(t, repo.UpdateSuspended(ctx, newID(t), time.Now().UTC()), apperror.ErrCanceled)
		})

		t.Run("既に停止済みの場合、ErrAlreadySuspendedを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "SUSPEND-AGAIN", nil)
				require.NoError(t, repo.Create(ctx, c))
				require.NoError(t, repo.UpdateSuspended(ctx, c.ID(), time.Now().UTC()))

				err := repo.UpdateSuspended(ctx, c.ID(), time.Now().UTC())

				require.ErrorIs(t, err, domaincampaign.ErrAlreadySuspended)
			})
		})
	})
}

func Test_repository_FindList(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("配布期間の開始が新しい順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// 隣接ペアの非逆転だけを見ると、期待する並びを名指ししていないことになる。
				// 2 件の相対位置そのものを固定する。
				older := newTestCampaignStartingAt(t, "LIST-ORDER-OLD", time.Now().UTC().Add(-48*time.Hour))
				require.NoError(t, repo.Create(ctx, older))
				newer := newTestCampaignStartingAt(t, "LIST-ORDER-NEW", time.Now().UTC().Add(-24*time.Hour))
				require.NoError(t, repo.Create(ctx, newer))

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 100, Offset: 0})

				require.NoError(t, err)
				assert.Less(t, indexOfCampaign(t, got, newer.ID()), indexOfCampaign(t, got, older.ID()))
			})
		})

		t.Run("期間の長さが1マイクロ秒のキャンペーンも日時を変えずに読み戻す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				startsAt := time.Now().UTC().Truncate(time.Microsecond)
				endsAt := startsAt.Add(time.Microsecond)
				couponExpiresAt := startsAt.Add(2 * time.Microsecond)
				base := newTestCampaign(t, "LIST-MICROSECOND", nil)
				template, err := domaincampaign.NewTemplate(domaincampaign.TemplateAttributes{
					DiscountKindName: base.Template().DiscountKindName(),
					DiscountValue:    base.Template().DiscountValue(),
					ScopeKindName:    base.Template().ScopeKindName(),
					UsableFrom:       &endsAt,
					ExpiresAt:        couponExpiresAt,
				})
				require.NoError(t, err)
				want, err := domaincampaign.New(base.ID(), domaincampaign.Attributes{
					Code:         base.Code(),
					Template:     template,
					StartsAt:     startsAt,
					EndsAt:       endsAt,
					TotalLimit:   base.TotalLimit(),
					PerUserLimit: base.PerUserLimit(),
				})
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, want))

				list, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 100, Offset: 0})

				require.NoError(t, err)
				got := list[indexOfCampaign(t, list, want.ID())]
				assert.WithinDuration(t, startsAt, got.StartsAt(), 0)
				assert.WithinDuration(t, endsAt, got.EndsAt(), 0)
				assert.WithinDuration(t, couponExpiresAt, got.Template().ExpiresAt(), 0)
				require.NotNil(t, got.Template().UsableFrom())
				assert.WithinDuration(t, endsAt, *got.Template().UsableFrom(), 0)
			})
		})

		t.Run("一覧の要素は、停止日時と発行済み枚数を含むすべての値を読み戻す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				maxAmount, minPurchase := int64(2000), int64(5000)
				targetID := mustParse(t, seedCategoryID)
				usableFrom := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond)
				base := newTestCampaign(t, "LIST-VALUES", func(a *domaincampaign.TemplateAttributes) {
					a.DiscountMaxAmount = &maxAmount
					a.MinPurchaseAmount = &minPurchase
					a.UsableFrom = &usableFrom
					a.ScopeKindName = "category"
					a.ScopeTargetID = &targetID
				})
				want, err := domaincampaign.Reconstruct(base.ID(), domaincampaign.Attributes{
					Code:         base.Code(),
					Template:     base.Template(),
					StartsAt:     base.StartsAt(),
					EndsAt:       base.EndsAt(),
					TotalLimit:   base.TotalLimit(),
					PerUserLimit: base.PerUserLimit(),
				}, 3, nil)
				require.NoError(t, err)
				require.NoError(t, repo.Create(ctx, want))
				suspendedAt := base.StartsAt().Add(time.Hour)
				require.NoError(t, repo.UpdateSuspended(ctx, want.ID(), suspendedAt))

				list, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 100, Offset: 0})

				require.NoError(t, err)
				got := list[indexOfCampaign(t, list, want.ID())]
				assert.Equal(t, want.Code(), got.Code())
				assert.Equal(t, "rate", got.Template().DiscountKindName())
				assert.True(t, want.Template().DiscountValue().Equal(got.Template().DiscountValue()))
				assert.Equal(t, &maxAmount, got.Template().DiscountMaxAmount())
				assert.Equal(t, "category", got.Template().ScopeKindName())
				assert.Equal(t, &targetID, got.Template().ScopeTargetID())
				assert.Equal(t, &minPurchase, got.Template().MinPurchaseAmount())
				require.NotNil(t, got.Template().UsableFrom())
				assert.WithinDuration(t, usableFrom, *got.Template().UsableFrom(), 0)
				assert.WithinDuration(t, want.Template().ExpiresAt(), got.Template().ExpiresAt(), 0)
				assert.WithinDuration(t, want.StartsAt(), got.StartsAt(), 0)
				assert.WithinDuration(t, want.EndsAt(), got.EndsAt(), 0)
				assert.Equal(t, want.TotalLimit(), got.TotalLimit())
				assert.Equal(t, want.PerUserLimit(), got.PerUserLimit())
				assert.Equal(t, 3, got.IssuedCount())
				require.NotNil(t, got.SuspendedAt())
				assert.WithinDuration(t, suspendedAt, *got.SuspendedAt(), 0)
			})
		})

		t.Run("取得件数の上限を超えて返さない", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "LIST-LIMIT-A", nil)))
				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "LIST-LIMIT-B", nil)))

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 1, Offset: 0})

				require.NoError(t, err)
				assert.Len(t, got, 1)
			})
		})

		t.Run("読み飛ばす件数の次から返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// seed のどのキャンペーンよりも後に始まる 2 件で、一覧の先頭を占める。
				second := newTestCampaignStartingAt(t, "LIST-OFFSET-2ND", time.Now().UTC().Add(40*24*time.Hour))
				require.NoError(t, repo.Create(ctx, second))
				first := newTestCampaignStartingAt(t, "LIST-OFFSET-1ST", time.Now().UTC().Add(50*24*time.Hour))
				require.NoError(t, repo.Create(ctx, first))

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 1, Offset: 1})

				require.NoError(t, err)
				require.Len(t, got, 1)
				assert.Equal(t, second.ID(), got[0].ID())
			})
		})

		t.Run("開始日時が同じ場合はIDの降順で返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				// seed のどのキャンペーンよりも後に始まる 2 件で、一覧の先頭を占める。
				startsAt := time.Now().UTC().Add(60 * 24 * time.Hour)
				a := newTestCampaignStartingAt(t, "LIST-TIE-A", startsAt)
				b := newTestCampaignStartingAt(t, "LIST-TIE-B", startsAt)
				require.NoError(t, repo.Create(ctx, a))
				require.NoError(t, repo.Create(ctx, b))
				want := []string{a.ID().String(), b.ID().String()}
				slices.Sort(want)
				slices.Reverse(want)

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 2, Offset: 0})

				require.NoError(t, err)
				require.Len(t, got, 2)
				assert.Equal(t, want, []string{got[0].ID().String(), got[1].ID().String()})
			})
		})

		t.Run("取得件数の上限が0の場合、nilでない空の一覧を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 0, Offset: 0})

				require.NoError(t, err)
				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})

		t.Run("末尾を超えて読み飛ばす場合、nilでない空の一覧を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				total, err := repo.CountAll(ctx)
				require.NoError(t, err)
				offset, err := safecast.IntToInt32(total)
				require.NoError(t, err)

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 10, Offset: offset})

				require.NoError(t, err)
				assert.NotNil(t, got)
				assert.Empty(t, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("取得件数の上限が負の場合、ErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "LIST-NEG-LIMIT", nil)))

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: -1, Offset: 0})

				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})

		t.Run("読み飛ばす件数が負の場合、ErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "LIST-NEG-OFFSET", nil)))

				got, err := repo.FindList(ctx, domaincampaign.ListParams{Limit: 1, Offset: -1})

				require.ErrorIs(t, err, apperror.ErrInternal)
				assert.Nil(t, got)
			})
		})
	})
}

func Test_checkPage(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("LimitとOffsetが0以上ならエラーを返さない", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, checkPage(context.Background(), domaincampaign.ListParams{}))
			require.NoError(t, checkPage(context.Background(), domaincampaign.ListParams{Limit: 1, Offset: 1}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("Limitだけが負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkPage(context.Background(), domaincampaign.ListParams{Limit: -1}), apperror.ErrInternal)
		})

		t.Run("Offsetだけが負数ならErrInternalを返す", func(t *testing.T) {
			t.Parallel()

			require.ErrorIs(t, checkPage(context.Background(), domaincampaign.ListParams{Offset: -1}), apperror.ErrInternal)
		})

		t.Run("負数でもコンテキストがキャンセル済みならErrCanceledを返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			require.ErrorIs(t, checkPage(ctx, domaincampaign.ListParams{Limit: -1}), apperror.ErrCanceled)
		})
	})
}

func Test_repository_CountAll(t *testing.T) {
	t.Parallel()

	testDB := testkit.NewTestDB(t)
	txm := testkit.NewTestTransactionRunner(t)
	repo := &repository{db: testDB, tracer: observability.NewMockInfraLayerTracer(t)}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("追加した分だけ件数が増える", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				before, err := repo.CountAll(ctx)
				require.NoError(t, err)

				require.NoError(t, repo.Create(ctx, newTestCampaign(t, "COUNT-ALL", nil)))

				after, err := repo.CountAll(ctx)
				require.NoError(t, err)
				assert.Equal(t, before+1, after)
			})
		})

		t.Run("停止済みも含めた表の行数を返す", func(t *testing.T) {
			t.Parallel()

			txm.WithinTx(func(ctx context.Context) {
				c := newTestCampaign(t, "COUNT-SUSPENDED", nil)
				require.NoError(t, repo.Create(ctx, c))
				require.NoError(t, repo.UpdateSuspended(ctx, c.ID(), time.Now().UTC()))
				var want int
				require.NoError(t, driver.New(ctx, testDB).QueryRow(ctx, "SELECT COUNT(*) FROM campaigns").Scan(&want))

				got, err := repo.CountAll(ctx)

				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キャンセル済みコンテキストではErrCanceledへ正規化して返す", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			_, err := repo.CountAll(ctx)

			require.ErrorIs(t, err, apperror.ErrCanceled)
		})
	})
}

// newTestCampaignStartingAt は、コードと配布期間の開始日時を指定したキャンペーンを組み立てます。
func newTestCampaignStartingAt(t *testing.T, code string, startsAt time.Time) *domaincampaign.Campaign {
	t.Helper()

	base := newTestCampaign(t, code, nil)
	c, err := domaincampaign.New(base.ID(), domaincampaign.Attributes{
		Code:         base.Code(),
		Template:     base.Template(),
		StartsAt:     startsAt.Truncate(time.Microsecond),
		EndsAt:       startsAt.Add(30 * 24 * time.Hour).Truncate(time.Microsecond),
		TotalLimit:   base.TotalLimit(),
		PerUserLimit: base.PerUserLimit(),
	})
	require.NoError(t, err)

	return c
}

// indexOfCampaign は、一覧の中で指定 ID が現れる位置を返します。見つからなければテストを失敗させます。
func indexOfCampaign(t *testing.T, cs domaincampaign.Campaigns, id uuid.UUID) int {
	t.Helper()

	for i, c := range cs {
		if c.ID() == id {
			return i
		}
	}
	t.Fatalf("キャンペーン %s が一覧に現れませんでした", id)

	return -1
}

// newClaimParams は、受け取り 1 件の入力を組み立てます。受給者は seed の利用者で固定します。
func newClaimParams(t *testing.T, couponID uuid.UUID, claimedByUser int) domaincampaign.ClaimParams {
	t.Helper()

	return domaincampaign.ClaimParams{
		ClaimedAt:     time.Now().UTC(),
		ClaimedByUser: claimedByUser,
		ClaimID:       newID(t),
		UserID:        mustParse(t, seedAliceUserID),
		CouponID:      couponID,
	}
}

// insertTestCoupon は、受け取り記録の外部キーを満たすためのクーポン行を 1 件立てて ID を返します。
// 受け取り記録はクーポンを参照するため、記録だけを単独で作ることはできません。
func insertTestCoupon(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver) uuid.UUID {
	t.Helper()

	id := newID(t)
	now := time.Now().UTC()
	_, err := driver.New(ctx, testDB).Exec(ctx,
		`INSERT INTO coupons (id, user_id, discount_kind, discount_value, scope_kind, expires_at, issued_at)
		 VALUES ($1, $2, 2, '0.10', 1, $3, $4)`,
		id, mustParse(t, seedAliceUserID), now.Add(30*24*time.Hour), now)
	require.NoError(t, err)

	return id
}

// setIssuedCount は、発行済み枚数を、ドメインを通さずに書き換えます。
func setIssuedCount(
	ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, campaignID uuid.UUID, issuedCount int,
) {
	t.Helper()

	_, err := driver.New(ctx, testDB).Exec(ctx,
		"UPDATE campaigns SET issued_count = $2 WHERE id = $1", campaignID, issuedCount)
	require.NoError(t, err)
}

func Test_rowToCampaign(t *testing.T) {
	t.Parallel()

	// validRow は、再構築に成功する行を組み立てます。
	validRow := func(t *testing.T) *model.Campaign {
		t.Helper()

		startsAt := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Microsecond)

		return &model.Campaign{
			ID:              newID(t),
			Code:            "WELCOME-2026",
			DiscountKind:    "rate",
			DiscountValue:   mustDecimal(t, "0.10"),
			ScopeKind:       "all",
			CouponExpiresAt: startsAt.Add(90 * 24 * time.Hour),
			StartsAt:        startsAt,
			EndsAt:          startsAt.Add(30 * 24 * time.Hour),
			TotalLimit:      10,
			PerUserLimit:    2,
			IssuedCount:     3,
		}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("永続化された行からキャンペーンを再構築する", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)

			got, err := rowToCampaign(row)

			require.NoError(t, err)
			assert.Equal(t, row.ID, got.ID())
			assert.Equal(t, "WELCOME-2026", got.Code().Value())
			assert.Equal(t, "rate", got.Template().DiscountKindName())
			assert.Equal(t, 3, got.IssuedCount())
			assert.False(t, got.IsSuspended())
		})

		t.Run("既知でない種別の名前でも再構築は成功する", func(t *testing.T) {
			t.Parallel()

			// 閉じた集合の権威はクーポン側にあり、キャンペーンは名前を保つだけである。
			// 名前の解決に失敗するのは受け取り時であって、読み込み時ではない。
			row := validRow(t)
			row.DiscountKind = "unknown"

			got, err := rowToCampaign(row)

			require.NoError(t, err)
			assert.Equal(t, "unknown", got.Template().DiscountKindName())
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("コードが形式を外れている場合、再構築エラーへ正規化する", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)
			row.Code = "SHORT"

			_, err := rowToCampaign(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("テンプレートが検証を通らない場合、再構築エラーへ正規化する", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)
			row.DiscountValue = mustDecimal(t, "0")

			_, err := rowToCampaign(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("発行済み枚数が総枚数上限を超えている場合、再構築エラーへ正規化する", func(t *testing.T) {
			t.Parallel()

			row := validRow(t)
			row.IssuedCount = row.TotalLimit + 1

			_, err := rowToCampaign(row)

			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

// newOverflowingCampaign は、int32 に収まらない上限を持つキャンペーンを組み立てます。
// ドメインは上限の大きさを制限しないため、この状態は正当に構築できます。
func newOverflowingCampaign(t *testing.T, totalLimit, perUserLimit int) *domaincampaign.Campaign {
	t.Helper()

	base := newTestCampaign(t, "OVERFLOW", nil)
	c, err := domaincampaign.New(base.ID(), domaincampaign.Attributes{
		Code:         base.Code(),
		Template:     base.Template(),
		StartsAt:     base.StartsAt(),
		EndsAt:       base.EndsAt(),
		TotalLimit:   totalLimit,
		PerUserLimit: perUserLimit,
	})
	require.NoError(t, err)

	return c
}

// mustDecimal は、テスト用に十進量を組み立てます。
func mustDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.Parse(s)
	require.NoError(t, err)

	return d
}

// campaignRowJSON は、campaigns の行を、除く列を外した JSON で返します。
func campaignRowJSON(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID, except ...string) string {
	t.Helper()

	var row string
	require.NoError(t, db.QueryRow(ctx,
		"SELECT (to_jsonb(r) - COALESCE($2::text[], '{}'))::text FROM campaigns AS r WHERE id = $1", id, except).Scan(&row))

	return row
}

// ageCampaign は、行の更新日時を過去に戻します。
// 更新日時の既定値もトランザクションの開始日時なので、戻さないと更新が書いたことを確かめられません。
func ageCampaign(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) {
	t.Helper()

	_, err := db.Exec(ctx, "UPDATE campaigns SET updated_at = NOW() - INTERVAL '1 day' WHERE id = $1", id)
	require.NoError(t, err)
}

// campaignUpdatedNow は、行の更新日時がトランザクションの開始日時と一致するかを返します。
func campaignUpdatedNow(ctx context.Context, t *testing.T, db driver.DBTX, id uuid.UUID) bool {
	t.Helper()

	var updated bool
	require.NoError(t, db.QueryRow(ctx, "SELECT updated_at = NOW() FROM campaigns WHERE id = $1", id).Scan(&updated))

	return updated
}

// requireRowLocked は、campaigns の行が FOR UPDATE でロックされていることを、別の接続から確かめます。
// FOR KEY SHARE は FOR UPDATE とだけ衝突するため、それより弱いロックでは失敗します。
func requireRowLocked(ctx context.Context, t *testing.T, testDB driver.DatabaseDriver, id uuid.UUID) {
	t.Helper()

	var locked uuid.UUID
	err := testDB.QueryRow(ctx, "SELECT id FROM campaigns WHERE id = $1 FOR KEY SHARE NOWAIT", id).Scan(&locked)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "55P03", pgErr.Code)
}
