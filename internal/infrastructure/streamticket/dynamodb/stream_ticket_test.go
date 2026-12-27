package dynamodb

import (
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/infrastructure/dynamodbclient/testkit"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
)

// この table は expires_at に TTL を張っている（TableSpec）。過ぎた期限で item を保存すると
// DynamoDB Local の掃除が assert より先に走り、消してはいけない ticket まで消える。したがって
// fixture の期限は固定日時ではなく、実行時刻を基準にした未来にする。
// 期限そのものの判定は Find の asOf 引数で行うため、この値が動いても検証は変わらない。
var (
	issuedAt = time.Now().UTC().Truncate(time.Second)
	expires  = issuedAt.Add(1 * time.Hour)
)

func newStore(t *testing.T) *store {
	t.Helper()

	c := testkit.NewTestClient(t)
	table := testkit.TableName(t, "stream_ticket")
	require.NoError(t, dynamodbclient.EnsureTable(t.Context(), c, TableSpec(table)))
	testkit.DeleteOnCleanup(t, c, table)

	return &store{c: c, table: table, tracer: observability.NewNoopTracerFactory(t).Infra()}
}

func ticket(hash realtime.TicketHash, subject string, destination realtime.StreamID) realtime.StreamTicket {
	return realtime.StreamTicket{
		Hash: hash, Subject: subject, Destination: destination, Scope: "read", InitialCursor: 3,
		IssuedAt: issuedAt, ExpiresAt: expires,
	}
}

func revocation(subject string, destination realtime.StreamID, until time.Time) realtime.TicketRevocation {
	return realtime.TicketRevocation{
		Subject: subject, Destination: destination, RevokedUntil: until, ExpiresAt: issuedAt.Add(2 * time.Hour),
	}
}

func isValid(t *testing.T, s *store, hash realtime.TicketHash) bool {
	t.Helper()

	_, ok, err := s.Find(t.Context(), hash, issuedAt)
	require.NoError(t, err)

	return ok
}

func TestNew(t *testing.T) {
	t.Parallel()

	assert.NotNil(t, New(testkit.NewTestClient(t), "realtime_stream_ticket_test", observability.NewNoopTracerFactory(t)))
}

func Test_store_Save(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("保存して hash で読み戻せる", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))

			got, ok, err := s.Find(t.Context(), "h1", issuedAt)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, ticket("h1", "alice", "stream-a"), got)
		})

		t.Run("同じ hash への再保存は上書きになる", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-b")))

			got, ok, err := s.Find(t.Context(), "h1", issuedAt)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, realtime.StreamID("stream-b"), got.Destination)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("hash が空なら ErrInvalidArgument", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.ErrorIs(t, s.Save(t.Context(), ticket("", "alice", "stream-a")), apperror.ErrInvalidArgument)
		})

		t.Run("table が無ければ ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			require.ErrorIs(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")), apperror.ErrUnavailable)
		})
	})
}

func Test_store_Find(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("期限内なら何度でも読める（reuse）", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))

			for range 3 {
				_, ok, err := s.Find(t.Context(), "h1", expires.Add(-time.Second))
				require.NoError(t, err)
				assert.True(t, ok)
			}
		})

		t.Run("期限ちょうどで ok=false になる", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))

			_, ok, err := s.Find(t.Context(), "h1", expires)
			require.NoError(t, err)
			assert.False(t, ok)
		})

		t.Run("無い hash は ok=false", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)

			_, ok, err := s.Find(t.Context(), "nope", issuedAt)
			require.NoError(t, err)
			assert.False(t, ok)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table が無ければ ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			_, _, err := s.Find(t.Context(), "h1", issuedAt)
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})

		t.Run("失効の記録の形が崩れていれば有効と答えず ErrInternal", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))
			broken := toRevocationItem(revocation("alice", "stream-a", issuedAt))
			broken[attrRevokedUntil] = &types.AttributeValueMemberS{Value: "x"}
			_, err := s.c.PutItem(t.Context(), &dynamodb.PutItemInput{TableName: aws.String(s.table), Item: broken})
			require.NoError(t, err)

			_, ok, err := s.Find(t.Context(), "h1", issuedAt)
			require.ErrorIs(t, err, apperror.ErrInternal)
			assert.False(t, ok)
		})
	})
}

func Test_store_Invalidate(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("subject × destination の ticket だけを、保存の直後の分も後から保存した分も無効にする", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))
			require.NoError(t, s.Save(t.Context(), ticket("h2", "alice", "stream-b")))
			require.NoError(t, s.Save(t.Context(), ticket("h3", "bob", "stream-a")))

			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt)))
			require.NoError(t, s.Save(t.Context(), ticket("h4", "alice", "stream-a")))

			assert.False(t, isValid(t, s, "h1"))
			assert.True(t, isValid(t, s, "h2"))
			assert.True(t, isValid(t, s, "h3"))
			assert.False(t, isValid(t, s, "h4"))
		})

		t.Run("発行時刻が RevokedUntil ちょうどまでを無効にし、1 ナノ秒でも後なら有効のまま", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			until := issuedAt.Add(500 * time.Millisecond)
			for hash, at := range map[realtime.TicketHash]time.Time{
				"before": until.Add(-time.Nanosecond), "at": until, "after": until.Add(time.Nanosecond),
			} {
				tk := ticket(hash, "alice", "stream-a")
				tk.IssuedAt = at
				require.NoError(t, s.Save(t.Context(), tk))
			}

			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", until)))

			assert.False(t, isValid(t, s, "before"))
			assert.False(t, isValid(t, s, "at"))
			assert.True(t, isValid(t, s, "after"))
		})

		t.Run("新しい失効は記録を延ばす", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))
			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt.Add(-time.Nanosecond))))
			require.True(t, isValid(t, s, "h1"))

			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt)))

			assert.False(t, isValid(t, s, "h1"))
		})

		t.Run("同じ失効と古い失効は成功し、記録を縮めない", func(t *testing.T) {
			t.Parallel()

			s := newStore(t)
			require.NoError(t, s.Save(t.Context(), ticket("h1", "alice", "stream-a")))
			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt)))

			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt)))
			require.NoError(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt.Add(-time.Minute))))

			assert.False(t, isValid(t, s, "h1"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("table が無ければ ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			require.ErrorIs(t, s.Invalidate(t.Context(), revocation("alice", "stream-a", issuedAt)), apperror.ErrUnavailable)
		})
	})
}

func Test_store_revoked(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録が無ければ失効していない", func(t *testing.T) {
			t.Parallel()

			got, err := newStore(t).revoked(t.Context(), ticket("h1", "alice", "stream-a"))
			require.NoError(t, err)
			assert.False(t, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("記録を読めなければ ErrUnavailable", func(t *testing.T) {
			t.Parallel()

			s := &store{c: testkit.NewTestClient(t), table: "test_missing_table", tracer: observability.NewNoopTracerFactory(t).Infra()}
			_, err := s.revoked(t.Context(), ticket("h1", "alice", "stream-a"))
			require.ErrorIs(t, err, apperror.ErrUnavailable)
		})
	})
}

func Test_revocationHash(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じ組は同じ key になり、ticket の hash に無い接頭辞が付く", func(t *testing.T) {
			t.Parallel()

			got := revocationHash("alice", "stream-a")
			assert.Equal(t, got, revocationHash("alice", "stream-a"))
			assert.Regexp(t, `^revocation#[0-9a-f]{64}$`, string(got))
		})

		t.Run("連結すると同じ文字列になる組を分ける", func(t *testing.T) {
			t.Parallel()

			assert.NotEqual(t, revocationHash("ab", "c"), revocationHash("a", "bc"))
			assert.NotEqual(t, revocationHash("a", "1:b"), revocationHash("a1:", "b"))
		})
	})
}

func Test_toRevocationItem(t *testing.T) {
	t.Parallel()

	until := time.Unix(1_700_000_000, 5).UTC()
	item := toRevocationItem(realtime.TicketRevocation{
		Subject: "alice", Destination: "stream-a", RevokedUntil: until, ExpiresAt: time.Unix(1_700_007_200, 0).UTC(),
	})

	assert.Equal(t, map[string]types.AttributeValue{
		attrTicketHash:   &types.AttributeValueMemberS{Value: string(revocationHash("alice", "stream-a"))},
		attrRevokedUntil: &types.AttributeValueMemberN{Value: "1700000000000000005"},
		attrExpiresAt:    &types.AttributeValueMemberN{Value: "1700007200"},
	}, item)
}

func Test_nanosAttr(t *testing.T) {
	t.Parallel()

	assert.Equal(t, &types.AttributeValueMemberN{Value: "1000000001"}, nanosAttr(time.Unix(1, 1)))
}

func Test_key(t *testing.T) {
	t.Parallel()

	assert.Equal(t, &types.AttributeValueMemberS{Value: "h"}, key("h")[attrTicketHash])
}

func Test_toItem(t *testing.T) {
	t.Parallel()

	item := toItem(ticket("h1", "alice", "stream-a"))
	assert.Equal(t, &types.AttributeValueMemberS{Value: "h1"}, item[attrTicketHash])
	assert.Equal(t, &types.AttributeValueMemberN{Value: "3"}, item[attrInitialCursor])
	assert.Equal(t, &types.AttributeValueMemberN{Value: strconv.FormatInt(expires.Unix(), 10)}, item[attrExpiresAt])
	assert.Equal(t, &types.AttributeValueMemberS{Value: "alice"}, item[attrSubject])
	assert.Equal(t, &types.AttributeValueMemberS{Value: "stream-a"}, item[attrDestination])
}

func Test_fromItem(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("toItem の結果を ticket に戻せる（期限は秒精度）", func(t *testing.T) {
			t.Parallel()

			got, err := fromItem(toItem(ticket("h1", "alice", "stream-a")))
			require.NoError(t, err)
			assert.Equal(t, ticket("h1", "alice", "stream-a"), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("initial_cursor が数値でなければ ErrInternal", func(t *testing.T) {
			t.Parallel()

			item := toItem(ticket("h1", "alice", "stream-a"))
			item[attrInitialCursor] = &types.AttributeValueMemberS{Value: "x"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})

		t.Run("issued_at が時刻でなければ ErrInternal", func(t *testing.T) {
			t.Parallel()

			item := toItem(ticket("h1", "alice", "stream-a"))
			item[attrIssuedAt] = &types.AttributeValueMemberS{Value: "yesterday"}
			_, err := fromItem(item)
			require.ErrorIs(t, err, apperror.ErrInternal)
		})
	})
}

func TestTableSpec(t *testing.T) {
	t.Parallel()

	spec := TableSpec("realtime_stream_ticket_test")
	assert.Equal(t, attrExpiresAt, spec.TTLAttribute)
	assert.Equal(t, attrTicketHash, aws.ToString(spec.KeySchema[0].AttributeName))
	require.Len(t, spec.Attributes, 1)
	assert.Equal(t, attrTicketHash, aws.ToString(spec.Attributes[0].AttributeName))
	assert.Empty(t, spec.GlobalSecondaryIndexes)
}
