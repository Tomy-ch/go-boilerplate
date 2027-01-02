package integration

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"go-boilerplate/internal/apperror"
	inquiries "go-boilerplate/internal/controller/handler/v1/inquiries"
	"go-boilerplate/internal/controller/handler/v1/inquiries/gen"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/authz"
	mock_authz "go-boilerplate/internal/usecase/boundary/authz/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	mock_realtime "go-boilerplate/internal/usecase/boundary/realtime/mock"
	inquiryuc "go-boilerplate/internal/usecase/inquiry"
	mock_inquiryuc "go-boilerplate/internal/usecase/inquiry/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
)

const inquiriesPath = "/v1/inquiries"

func TestV1Inquiries_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("一覧は200で要約の配列を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)

			uc := mock_inquiryuc.NewMockUsecase(ctrl)
			uc.EXPECT().ListInquiries(gomock.Any(), gomock.Any(), gomock.Any()).Return(
				&inquiryuc.InquiryListView{Items: []inquiryuc.InquirySummaryView{{
					ID:        uuidtestkit.NewTestFromSalt(t, "int_inq"),
					UserID:    uuidtestkit.NewTestFromSalt(t, "int_inq_user"),
					CreatedAt: time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC),
					UpdatedAt: time.Date(2026, time.September, 1, 11, 0, 0, 0, time.UTC),
				}}, StreamCursor: 9007199254740993}, nil,
			)

			inquiries.BindHandler(e, observability.NewNoopTracerFactory(t), uc)

			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "int_admin"))
			actual := StartServer(t, e).DoJSON(http.MethodGet, inquiriesPath, nil, headers)

			require.Equal(t, http.StatusOK, actual.StatusCode)
			assertStreamCursor(t, actual, "9007199254740993")
			AssertJSONResponseType[gen.InquiryListResponse](t, actual)
		})

		t.Run("取得の間に更新が無ければ、続きのページで残りの行を1度ずつ返す", func(t *testing.T) {
			t.Parallel()

			first, second := listedInquiry(t, "a", 4), listedInquiry(t, "b", 3)
			third, fourth := listedInquiry(t, "c", 2), listedInquiry(t, "d", 1)
			list := serveInquiryList(t, storeInquiries(fourth, third, first, second))

			page := list("?first=2")
			assert.Equal(t, inquiryIDs(first, second), itemIDs(page))
			require.NotNil(t, page.NextCursor)

			next := list("?first=1&after=" + url.QueryEscape(*page.NextCursor))
			assert.Equal(t, inquiryIDs(third), itemIDs(next))
			require.NotNil(t, next.NextCursor)

			last := list("?first=1&after=" + url.QueryEscape(*next.NextCursor))
			assert.Equal(t, inquiryIDs(fourth), itemIDs(last))
			assert.Nil(t, last.NextCursor)
		})

		t.Run("更新日時が同じ行も、ページをまたいで1度ずつ返す", func(t *testing.T) {
			t.Parallel()

			rows := []*domaininquiry.Inquiry{listedInquiry(t, "a", 1), listedInquiry(t, "b", 1), listedInquiry(t, "c", 1)}
			list := serveInquiryList(t, storeInquiries(rows...))

			page := list("?first=2")
			require.Len(t, page.Items, 2)
			require.NotNil(t, page.NextCursor)
			rest := list("?first=2&after=" + url.QueryEscape(*page.NextCursor))

			assert.ElementsMatch(t, inquiryIDs(rows...), append(itemIDs(page), itemIDs(rest)...))
			assert.Nil(t, rest.NextCursor)
		})

		t.Run("ページの取得の間に更新された行は、続きのページに現れず、最初のページから取り直すと先頭に現れる", func(t *testing.T) {
			t.Parallel()

			first, second := listedInquiry(t, "a", 3), listedInquiry(t, "b", 2)
			stored := storeInquiries(first, second, listedInquiry(t, "c", 1))
			list := serveInquiryList(t, stored)

			page := list("?first=2")
			assert.Equal(t, inquiryIDs(first, second), itemIDs(page))
			require.NotNil(t, page.NextCursor)

			updated := listedInquiry(t, "c", 4)
			stored.Store(&[]*domaininquiry.Inquiry{first, second, updated})

			rest := list("?first=2&after=" + url.QueryEscape(*page.NextCursor))
			assert.NotNil(t, rest.Items)
			assert.Empty(t, rest.Items)
			assert.Nil(t, rest.NextCursor)

			reread := list("?first=2")
			require.Equal(t, inquiryIDs(updated, first), itemIDs(reread))
			assert.True(t, updated.UpdatedAt().Equal(reread.Items[0].UpdatedAt))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("管理者以外の一覧取得は403を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			ctrl := gomock.NewController(t)

			uc := mock_inquiryuc.NewMockUsecase(ctrl)
			uc.EXPECT().ListInquiries(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(nil, apperror.ErrPermissionDenied)

			inquiries.BindHandler(e, observability.NewNoopTracerFactory(t), uc)
			UseAppErrorHandler(t, e)

			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "int_user"))
			actual := StartServer(t, e).DoJSON(http.MethodGet, inquiriesPath, nil, headers)

			AssertErrorResponse(t, actual, http.StatusForbidden)
		})

		t.Run("未認証の一覧取得は401を返す", func(t *testing.T) {
			t.Parallel()

			e := echo.New()
			uc := mock_inquiryuc.NewMockUsecase(gomock.NewController(t))
			inquiries.BindHandler(e, observability.NewNoopTracerFactory(t), uc)
			UseAppErrorHandler(t, e)

			actual := StartServer(t, e).DoJSON(http.MethodGet, inquiriesPath, nil, nil)

			AssertErrorResponse(t, actual, http.StatusUnauthorized)
		})
	})
}

func Test_listForOperator(t *testing.T) {
	t.Parallel()

	oldest, older := listedInquiry(t, "d", 0), listedInquiry(t, "a", 1)
	low, high := listedInquiry(t, "b", 2), listedInquiry(t, "c", 2)
	if low.ID().String() > high.ID().String() {
		low, high = high, low
	}
	rows := []*domaininquiry.Inquiry{older, low, oldest, high}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("更新日時の新しい順、同時刻はIDの降順に、上限の件数まで返す", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, inquiryIDs(high, low, older, oldest), inquiryIDs(listForOperator(rows, domaininquiry.ListParams{Limit: 4})...))
			assert.Equal(t, inquiryIDs(high, low), inquiryIDs(listForOperator(rows, domaininquiry.ListParams{Limit: 2})...))
		})

		t.Run("カーソルの行とその前の行を含まず、後ろの行を上限の件数まで返す", func(t *testing.T) {
			t.Parallel()

			sameTime := &domaininquiry.Cursor{UpdatedAt: high.UpdatedAt(), ID: high.ID()}
			assert.Equal(t, inquiryIDs(low, older), inquiryIDs(listForOperator(rows, domaininquiry.ListParams{Cursor: sameTime, Limit: 2})...))

			after := &domaininquiry.Cursor{UpdatedAt: low.UpdatedAt(), ID: low.ID()}

			assert.Equal(t, inquiryIDs(older, oldest), inquiryIDs(listForOperator(rows, domaininquiry.ListParams{Cursor: after, Limit: 2})...))
			assert.Equal(t, inquiryIDs(older), inquiryIDs(listForOperator(rows, domaininquiry.ListParams{Cursor: after, Limit: 1})...))
		})
	})
}

func assertStreamCursor(t *testing.T, res *http.Response, want string) {
	t.Helper()

	raw, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, res.Body.Close())
	res.Body = io.NopCloser(bytes.NewReader(raw))

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	assert.Equal(t, want, body["streamCursor"])
}

func storeInquiries(rows ...*domaininquiry.Inquiry) *atomic.Pointer[[]*domaininquiry.Inquiry] {
	stored := new(atomic.Pointer[[]*domaininquiry.Inquiry])
	stored.Store(&rows)

	return stored
}

func listedInquiry(t *testing.T, salt string, updatedMicros int) *domaininquiry.Inquiry {
	t.Helper()

	i, err := domaininquiry.Reconstruct(uuidtestkit.NewTestFromSalt(t, "int_inq_"+salt), domaininquiry.Attributes{
		UserID:    uuidtestkit.NewTestFromSalt(t, "int_inq_user_"+salt),
		CreatedAt: time.Date(2026, time.September, 1, 10, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, time.September, 1, 11, 0, 0, updatedMicros*int(time.Microsecond), time.UTC),
	})
	require.NoError(t, err)

	return i
}

func inquiryIDs(rows ...*domaininquiry.Inquiry) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID().String())
	}

	return ids
}

func itemIDs(page gen.InquiryListResponse) []string {
	ids := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.Id.String())
	}

	return ids
}

func serveInquiryList(
	t *testing.T, stored *atomic.Pointer[[]*domaininquiry.Inquiry],
) func(query string) gen.InquiryListResponse {
	t.Helper()

	ctrl := gomock.NewController(t)
	authorizer := mock_authz.NewMockAuthorizer(ctrl)
	authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any(), authz.ActionInquiryList, gomock.Any()).Return(nil).AnyTimes()
	sequences := mock_realtime.NewMockSequenceAllocator(ctrl)
	sequences.EXPECT().Current(gomock.Any(), gomock.Any()).Return(rt.Sequence(1), true, nil).AnyTimes()
	repo := mock_inquiry.NewMockRepository(ctrl)
	repo.EXPECT().ListForOperator(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, params domaininquiry.ListParams) ([]*domaininquiry.Inquiry, error) {
			return listForOperator(*stored.Load(), params), nil
		},
	).AnyTimes()

	e := echo.New()
	tracers := observability.NewNoopTracerFactory(t)
	inquiries.BindHandler(e, tracers, inquiryuc.New(inquiryuc.Deps{
		Repo: repo, Sequences: sequences, Authorizer: authorizer, Tracer: tracers,
	}))
	UseAppErrorHandler(t, e)
	headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "int_admin"))
	srv := StartServer(t, e)

	return func(query string) gen.InquiryListResponse {
		t.Helper()

		res := srv.DoJSON(http.MethodGet, inquiriesPath+query, nil, headers)
		require.Equal(t, http.StatusOK, res.StatusCode)
		var page gen.InquiryListResponse
		require.NoError(t, json.NewDecoder(res.Body).Decode(&page))

		return page
	}
}

func listForOperator(rows []*domaininquiry.Inquiry, params domaininquiry.ListParams) []*domaininquiry.Inquiry {
	newestFirst := func(aAt time.Time, aID uuid.UUID, bAt time.Time, bID uuid.UUID) int {
		return cmp.Or(bAt.Compare(aAt), strings.Compare(bID.String(), aID.String()))
	}
	page := slices.SortedFunc(slices.Values(rows), func(a, b *domaininquiry.Inquiry) int {
		return newestFirst(a.UpdatedAt(), a.ID(), b.UpdatedAt(), b.ID())
	})
	if after := params.Cursor; after != nil {
		page = slices.DeleteFunc(page, func(i *domaininquiry.Inquiry) bool {
			return newestFirst(i.UpdatedAt(), i.ID(), after.UpdatedAt, after.ID) <= 0
		})
	}

	return page[:min(len(page), params.Limit)]
}
