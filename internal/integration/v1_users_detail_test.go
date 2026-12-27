package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	detail "go-boilerplate/internal/controller/handler/v1/users/detail"
	detailgen "go-boilerplate/internal/controller/handler/v1/users/detail/gen"
	"go-boilerplate/internal/controller/worker/withdrawalarchive"
	domaininquiry "go-boilerplate/internal/domain/inquiry"
	mock_inquiry "go-boilerplate/internal/domain/inquiry/mock"
	domainuser "go-boilerplate/internal/domain/user"
	"go-boilerplate/internal/logging"
	"go-boilerplate/internal/observability"
	mock_auth "go-boilerplate/internal/usecase/boundary/auth/mock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	rttestkit "go-boilerplate/internal/usecase/boundary/realtime/testkit"
	workerbd "go-boilerplate/internal/usecase/boundary/worker"
	"go-boilerplate/internal/usecase/inquiry"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
	"go-boilerplate/internal/usecase/user"
	mock_user "go-boilerplate/internal/usecase/user/mock"
	"go-boilerplate/internal/usecase/withdrawal"
	mock_withdrawal "go-boilerplate/internal/usecase/withdrawal/mock"
	"go-boilerplate/pkg/uuid"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"
	"go-boilerplate/pkg/xerrors"

	"github.com/labstack/echo/v5"
	"github.com/oapi-codegen/runtime/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const (
	detailPath       = "/v1/users/123e4567-e89b-12d3-a456-426614174000"
	withdrawnSubject = "subject-withdrawn"
	otherSubject     = "subject-other"
	inquiryFeed      = rt.StreamID("inquiry-feed")
)

// flakyTicketStore は、最初の failures 回だけ無効化に失敗する store です。
type flakyTicketStore struct {
	*rttestkit.StreamTicketStore

	failures int
}

// flakyNotifier は、最初の failures 回だけ失効の通知に失敗します。
type flakyNotifier struct {
	rt.RevocationNotifier

	failures int
}

// withdrawalFixture は、退会 API から SSE の接続が閉じるまでを、退会の成否だけを stub にして繋いだ一式です。
type withdrawalFixture struct {
	*revocationFixture

	users        *mock_user.MockUsecase
	archive      *mock_user.MockArchiveUsecase
	usecase      withdrawal.Usecase
	target       uuid.UUID
	conversation rt.StreamID
}

func TestV1UsersDetail_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GET /v1/users/{userId}がUserResponseを返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			expectedDTO := user.UserView{
				FirstName: "User1", LastName: "One", Email: "user1@example.com", Phone: "09000000000",
				PostalCode: "150-0041", PrefectureName: "Tokyo", City: "Shibuya", Street: "1-2-3",
			}
			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().GetUser(gomock.Any(), gomock.Any(), gomock.Any()).Return(expectedDTO, nil)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-get"))

			actual := StartServer(t, e).DoJSON(http.MethodGet, detailPath, nil, headers)
			assert.Equal(t, http.StatusOK, actual.StatusCode)
			AssertJSONResponseType[detailgen.UserResponse](t, actual)
		})

		t.Run("PUT /v1/users/{userId}が更新後のUserResponseを返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().
				UpdateUser(gomock.Any(), gomock.Any(), gomock.Any(), gomock.AssignableToTypeOf(&user.UpdateProfileParams{})).
				Return(user.UserView{FirstName: "First", Email: "put@example.com"}, nil)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-put"))

			body := &detailgen.PutUsersDetailJSONRequestBody{
				FirstName: "First", LastName: "Last", Email: types.Email("put@example.com"),
				Phone: "09000000000", PostalCode: "123-4567", Prefecture: "Tokyo",
				City: "Shibuya", Street: "1-1-1", Building: new("Building"),
			}

			actual := StartServer(t, e).DoJSON(http.MethodPut, detailPath, body, headers)
			assert.Equal(t, http.StatusOK, actual.StatusCode)
			AssertJSONResponseType[detailgen.UserResponse](t, actual)
		})

		t.Run("PATCH /v1/users/{userId}が部分更新後のUserResponseを返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().
				UpdateUserPartially(gomock.Any(), gomock.Any(), gomock.Any(), gomock.AssignableToTypeOf(&user.PatchParamsDTO{})).
				Return(user.UserView{FirstName: "Patched", Email: "patch@example.com"}, nil)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-patch"))

			body := &detailgen.PatchUsersDetailJSONRequestBody{
				FirstName: new("Patched"),
			}

			actual := StartServer(t, e).DoJSON(http.MethodPatch, detailPath, body, headers)
			assert.Equal(t, http.StatusOK, actual.StatusCode)
			AssertJSONResponseType[detailgen.UserResponse](t, actual)
		})

		t.Run("DELETE /v1/users/{userId}が削除を行い204を返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			uid := uuidtestkit.NewTestFromSalt(t, "me-delete")
			wd := mock_withdrawal.NewMockUsecase(ctrl)
			wd.EXPECT().Withdraw(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			detail.BindHandler(e, tf, mock_user.NewMockUsecase(ctrl), wd)
			headers := MakeAvailableUserID(t, e, uid)

			actual := StartServer(t, e).DoJSON(http.MethodDelete, detailPath, nil, headers)
			assert.Equal(t, http.StatusNoContent, actual.StatusCode)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("GET /v1/users/{userId}がErrNotFoundで404を返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().GetUser(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(user.UserView{}, apperror.ErrNotFound)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-get-404"))

			actual := StartServer(t, e).DoJSON(http.MethodGet, detailPath, nil, headers)
			AssertErrorResponse(t, actual, http.StatusNotFound)
		})

		t.Run("GET /v1/users/{userId}がErrInternalで500を返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().GetUser(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(user.UserView{}, apperror.ErrInternal)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-get-500"))

			actual := StartServer(t, e).DoJSON(http.MethodGet, detailPath, nil, headers)
			AssertErrorResponse(t, actual, http.StatusInternalServerError)
		})

		t.Run("PUT /v1/users/{userId}が複数フィールド不正で422とdetailsを返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			validationErr := apperror.WithDetails(xerrors.Join(
				xerrors.Wrap(domainuser.ErrInvalidFirstName, "length must be between 1 and 100 characters (got 0)"),
				xerrors.Wrap(domainuser.ErrInvalidEmail, "length must be between 1 and 100 characters (got 101)"),
			), domainuser.FieldFirstName, domainuser.FieldEmail)
			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().
				UpdateUser(gomock.Any(), gomock.Any(), gomock.Any(), gomock.AssignableToTypeOf(&user.UpdateProfileParams{})).
				Return(user.UserView{}, validationErr)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-put-422"))

			body := &detailgen.PutUsersDetailJSONRequestBody{
				FirstName: "First", LastName: "Last", Email: types.Email("put@example.com"),
				Phone: "09000000000", PostalCode: "123-4567", Prefecture: "Tokyo",
				City: "Shibuya", Street: "1-1-1",
			}

			actual := StartServer(t, e).DoJSON(http.MethodPut, detailPath, body, headers)
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			require.NotNil(t, errResp.Details)
			assert.Equal(t, []string{domainuser.FieldFirstName, domainuser.FieldEmail}, *errResp.Details)
			// 理由文はログ専用であり、レスポンスの details には露出しない
			assert.NotContains(t, *errResp.Details, "length must be between 1 and 100 characters (got 0)")
		})

		t.Run("PATCH /v1/users/{userId}が単一フィールド不正で422とdetailsを返す", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			validationErr := apperror.WithDetails(
				xerrors.Wrap(domainuser.ErrInvalidFirstName, "length must be between 1 and 100 characters (got 0)"),
				domainuser.FieldFirstName,
			)
			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().
				UpdateUserPartially(gomock.Any(), gomock.Any(), gomock.Any(), gomock.AssignableToTypeOf(&user.PatchParamsDTO{})).
				Return(user.UserView{}, validationErr)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-patch-422"))

			body := &detailgen.PatchUsersDetailJSONRequestBody{
				FirstName: new(""),
			}

			actual := StartServer(t, e).DoJSON(http.MethodPatch, detailPath, body, headers)
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			require.NotNil(t, errResp.Details)
			assert.Equal(t, []string{domainuser.FieldFirstName}, *errResp.Details)
		})

		t.Run("DELETE /v1/users/{userId}が進行中購入の衝突(usecase)を409へ変換する", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			wd := mock_withdrawal.NewMockUsecase(ctrl)
			wd.EXPECT().Withdraw(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(apperror.ErrConflict)

			detail.BindHandler(e, tf, mock_user.NewMockUsecase(ctrl), wd)
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-delete-409"))

			actual := StartServer(t, e).DoJSON(http.MethodDelete, detailPath, nil, headers)
			AssertErrorResponse(t, actual, http.StatusConflict)
		})

		t.Run("DELETE /v1/users/{userId}が権限エラー(usecase)を403へ変換する", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			wd := mock_withdrawal.NewMockUsecase(ctrl)
			wd.EXPECT().Withdraw(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(apperror.ErrPermissionDenied)

			detail.BindHandler(e, tf, mock_user.NewMockUsecase(ctrl), wd)
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-delete-403"))

			actual := StartServer(t, e).DoJSON(http.MethodDelete, detailPath, nil, headers)
			AssertErrorResponse(t, actual, http.StatusForbidden)
		})

		t.Run("DELETE /v1/users/{userId}が退会済み(usecase)を404へ変換する", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			wd := mock_withdrawal.NewMockUsecase(ctrl)
			wd.EXPECT().Withdraw(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(apperror.ErrNotFound)

			detail.BindHandler(e, tf, mock_user.NewMockUsecase(ctrl), wd)
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-delete-404"))

			actual := StartServer(t, e).DoJSON(http.MethodDelete, detailPath, nil, headers)
			AssertErrorResponse(t, actual, http.StatusNotFound)
		})

		t.Run("details未対応のGETはMeta付きエラーでもdetailsを返さない(fail-closed)", func(t *testing.T) {
			t.Parallel()
			e := echo.New()
			UseAppErrorHandler(t, e)
			ctrl := gomock.NewController(t)
			tf := observability.NewNoopTracerFactory(t)

			// GET /v1/users/{userId} は OpenAPI で ErrorResponseWithDetails を宣言していない(opt-in 外)。
			// Meta に details が付いていても errorhandler が fail-closed で落とす。
			metaErr := apperror.WithDetails(
				xerrors.Wrap(domainuser.ErrInvalidFirstName, "length must be between 1 and 100 characters (got 0)"),
				domainuser.FieldFirstName,
			)
			mockApp := mock_user.NewMockUsecase(ctrl)
			mockApp.EXPECT().GetUser(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(user.UserView{}, metaErr)

			detail.BindHandler(e, tf, mockApp, mock_withdrawal.NewMockUsecase(ctrl))
			headers := MakeAvailableUserID(t, e, uuidtestkit.NewTestFromSalt(t, "me-get-nodetails"))

			actual := StartServer(t, e).DoJSON(http.MethodGet, detailPath, nil, headers)
			errResp := AssertErrorResponseBody(t, actual, http.StatusUnprocessableEntity)
			assert.Nil(t, errResp.Details)
		})
	})
}

func (s *flakyTicketStore) Invalidate(ctx context.Context, revocation rt.TicketRevocation) error {
	if s.failures > 0 {
		s.failures--

		return apperror.ErrUnavailable
	}

	return s.StreamTicketStore.Invalidate(ctx, revocation)
}

func (n *flakyNotifier) NotifyRevoked(ctx context.Context, subject string, destination rt.StreamID) error {
	if n.failures > 0 {
		n.failures--

		return apperror.ErrUnavailable
	}

	return n.RevocationNotifier.NotifyRevoked(ctx, subject, destination)
}

func newWithdrawalFixture(t *testing.T, invalidateFailures, notifyFailures int) *withdrawalFixture {
	t.Helper()

	target, err := uuid.Parse("123e4567-e89b-12d3-a456-426614174000")
	require.NoError(t, err)
	thread, err := domaininquiry.Reconstruct(uuidtestkit.NewTestFromSalt(t, "thread"), domaininquiry.Attributes{
		UserID: target, CreatedAt: sseNow.Add(-time.Hour), UpdatedAt: sseNow.Add(-time.Hour),
	})
	require.NoError(t, err)

	tickets := &flakyTicketStore{StreamTicketStore: rttestkit.NewStreamTicketStore(), failures: invalidateFailures}
	f := newRevocationServerWithStore(t, tickets)
	conversation := rt.StreamID(thread.ID().String())
	for _, destination := range []rt.StreamID{conversation, inquiryFeed} {
		e := sseEvent(1)
		e.StreamID = destination
		f.log.Seed(e)
	}

	ctrl := gomock.NewController(t)
	tf := observability.NewNoopTracerFactory(t)
	inquiries := mock_inquiry.NewMockRepository(ctrl)
	inquiries.EXPECT().FindActiveByUserID(gomock.Any(), target).Return(thread, nil).AnyTimes()
	subjects := mock_auth.NewMockSubjectFinder(ctrl)
	subjects.EXPECT().FindSubjectsByUserID(gomock.Any(), target).Return([]string{withdrawnSubject}, nil).AnyTimes()
	notifier := &flakyNotifier{RevocationNotifier: fanoutToRegistry{registry: f.registry}, failures: notifyFailures}

	users := mock_user.NewMockUsecase(ctrl)
	archive := mock_user.NewMockArchiveUsecase(ctrl)

	return &withdrawalFixture{
		revocationFixture: f,
		users:             users,
		archive:           archive,
		usecase: withdrawal.New(users, archive,
			inquiry.NewRevocation(inquiries, subjects, ucrealtime.NewAccessRevoker(tickets, notifier, f.clk, tf), tf),
			logging.NewTestLogger(t), tf),
		target:       target,
		conversation: conversation,
	}
}

// withdraw は、operator として退会 API を呼び、応答のステータスを返します。
func (f *withdrawalFixture) withdraw(t *testing.T, operator uuid.UUID) int {
	t.Helper()

	e := echo.New()
	UseAppErrorHandler(t, e)
	detail.BindHandler(e, observability.NewNoopTracerFactory(t), f.users, f.usecase)
	headers := MakeAvailableUserID(t, e, operator)

	return StartServer(t, e).DoJSON(http.MethodDelete, detailPath, nil, headers).StatusCode
}

// deliverWithdrawn は、退会イベントを本物の worker の Handler へ 1 回配送します。
func (f *withdrawalFixture) deliverWithdrawn(t *testing.T) error {
	t.Helper()

	w := withdrawalarchive.New(nil, nil, f.usecase, observability.NewNoopTracerFactory(t), logging.NewTestLogger(t))

	return w.Handler().Handle(context.Background(), workerbd.Message{
		ID:         "message-1",
		Body:       []byte(`{"userId":"` + f.target.String() + `","deletedAt":"2026-01-10T00:00:00Z"}`),
		Attributes: map[string]string{workerbd.AttrEventType: "user.withdrawn.v1"},
	})
}

// open は、subject の ticket で destination へ繋ぎ、最初の event まで読みます。使った接続先も返します。
func (f *withdrawalFixture) open(t *testing.T, subject string, destination rt.StreamID) (*sseClient, string) {
	t.Helper()

	path := f.path(destination, f.issueFor(t, subject, destination))
	c, res := connectSSE(t, f.srv, path)
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.Equal(t, "1", c.next().id)

	return c, path
}

func (f *withdrawalFixture) path(destination rt.StreamID, ticket string) string {
	return "/v1/streams/" + destination.String() + "?ticket=" + ticket
}

// assertStopped は、接続が STOP で閉じ、同じ ticket では繋ぎ直せないことを確かめます。
func (f *withdrawalFixture) assertStopped(t *testing.T, c *sseClient, path string) {
	t.Helper()

	c.next()
	require.NotNil(t, c.lastControl)
	assert.Equal(t, "STOP", string(c.lastControl.Action))
	f.assertRefused(t, path)
}

func (f *withdrawalFixture) assertRefused(t *testing.T, path string) {
	t.Helper()

	_, res := connectSSE(t, f.srv, path)
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
}

// assertAlive は、接続が閉じられておらず、次の event を受け取れることを確かめます。
func (f *withdrawalFixture) assertAlive(t *testing.T, c *sseClient, destination rt.StreamID) {
	t.Helper()

	e := sseEvent(2)
	e.StreamID = destination
	f.log.Seed(e)
	f.registry.Wake(context.Background(), destination, 2)
	assert.Equal(t, "2", c.next().id)
}

func TestV1UsersDetail_WithdrawalClosesStreams_Integration(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		withdrawn := func(t *testing.T, operator func(f *withdrawalFixture) uuid.UUID) {
			t.Helper()

			f := newWithdrawalFixture(t, 0, 0)
			f.users.EXPECT().DeleteUser(gomock.Any(), gomock.Any(), f.target).Return(nil)
			thread, threadPath := f.open(t, withdrawnSubject, f.conversation)
			feed, feedPath := f.open(t, withdrawnSubject, inquiryFeed)
			other, _ := f.open(t, otherSubject, inquiryFeed)

			require.Equal(t, http.StatusNoContent, f.withdraw(t, operator(f)))

			f.assertStopped(t, thread, threadPath)
			f.assertStopped(t, feed, feedPath)
			f.assertAlive(t, other, inquiryFeed)
		}

		t.Run("本人の退会で、本人の会話とfeedの接続だけが閉じ、同じticketは401になる", func(t *testing.T) {
			t.Parallel()
			withdrawn(t, func(f *withdrawalFixture) uuid.UUID { return f.target })
		})

		t.Run("管理者の操作でも、対象のユーザーの接続だけが閉じる", func(t *testing.T) {
			t.Parallel()
			withdrawn(t, func(*withdrawalFixture) uuid.UUID { return uuidtestkit.NewTestFromSalt(t, "admin") })
		})

		t.Run("退会の前に始まった発券が後から終わっても、そのticketでは接続できない", func(t *testing.T) {
			t.Parallel()

			f := newWithdrawalFixture(t, 0, 0)
			f.users.EXPECT().DeleteUser(gomock.Any(), gomock.Any(), f.target).Return(nil)
			require.Equal(t, http.StatusNoContent, f.withdraw(t, f.target))

			f.passMinutes(t, 1)
			f.assertRefused(t, f.path(f.conversation, f.issueFor(t, withdrawnSubject, f.conversation)))
		})

		t.Run("直後の無効化に失敗しても退会は成立し、退会イベントで接続が閉じる", func(t *testing.T) {
			t.Parallel()

			f := newWithdrawalFixture(t, 2, 0)
			f.users.EXPECT().DeleteUser(gomock.Any(), gomock.Any(), f.target).Return(nil)
			f.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), gomock.Any()).Return("path", nil)
			c, path := f.open(t, withdrawnSubject, f.conversation)

			require.Equal(t, http.StatusNoContent, f.withdraw(t, f.target))
			f.assertAlive(t, c, f.conversation)

			require.NoError(t, f.deliverWithdrawn(t))
			f.assertStopped(t, c, path)
		})

		t.Run("直後の通知だけに失敗したらticketはすぐ無効になり、退会イベントで接続が閉じる", func(t *testing.T) {
			t.Parallel()

			f := newWithdrawalFixture(t, 0, 2)
			f.users.EXPECT().DeleteUser(gomock.Any(), gomock.Any(), f.target).Return(nil)
			f.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), gomock.Any()).Return("path", nil)
			c, path := f.open(t, withdrawnSubject, f.conversation)

			require.Equal(t, http.StatusNoContent, f.withdraw(t, f.target))
			f.assertRefused(t, path)
			f.assertAlive(t, c, f.conversation)

			require.NoError(t, f.deliverWithdrawn(t))
			f.assertStopped(t, c, path)
		})

		t.Run("証跡の保存に失敗した配送でも接続は閉じ、再配送で保存まで終わる", func(t *testing.T) {
			t.Parallel()

			f := newWithdrawalFixture(t, 0, 0)
			gomock.InOrder(
				f.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), gomock.Any()).Return("", apperror.ErrUnavailable),
				f.archive.EXPECT().ArchiveWithdrawal(gomock.Any(), gomock.Any()).Return("path", nil),
			)
			c, path := f.open(t, withdrawnSubject, f.conversation)

			require.ErrorIs(t, f.deliverWithdrawn(t), apperror.ErrUnavailable)
			f.assertStopped(t, c, path)

			require.NoError(t, f.deliverWithdrawn(t))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("退会が拒否されたら接続は閉じず、ticketも使える", func(t *testing.T) {
			t.Parallel()

			f := newWithdrawalFixture(t, 0, 0)
			f.users.EXPECT().DeleteUser(gomock.Any(), gomock.Any(), f.target).Return(apperror.ErrConflict)
			c, path := f.open(t, withdrawnSubject, f.conversation)

			require.Equal(t, http.StatusConflict, f.withdraw(t, f.target))

			f.assertAlive(t, c, f.conversation)
			_, res := connectSSE(t, f.srv, path)
			assert.Equal(t, http.StatusOK, res.StatusCode)
		})
	})
}
