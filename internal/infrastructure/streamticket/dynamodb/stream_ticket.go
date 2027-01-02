package dynamodb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/dynamodbclient"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

const (
	// itemKind / revocationItemKind は、item の形が崩れていたときのエラー文に載せる種類です。
	itemKind            = "stream ticket"
	revocationItemKind  = "stream ticket revocation"
	revocationKeyPrefix = "revocation#"
)

// store は、realtime.StreamTicketStore の DynamoDB 実装です。
type store struct {
	c      *dynamodb.Client
	table  string
	tracer observability.LayerTracer
}

// New は、table を指す StreamTicketStore 実装を生成します。
func New(c *dynamodb.Client, table string, tf observability.TracerFactory) realtime.StreamTicketStore {
	return &store{c: c, table: table, tracer: tf.Infra()}
}

// Save は、ticket を hash を key として保存します（同じ hash は上書き）。
func (s *store) Save(ctx context.Context, ticket realtime.StreamTicket) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	if ticket.Hash == "" {
		return xerrors.Wrap(apperror.ErrInvalidArgument, "save ticket: hash is empty")
	}

	_, err := s.c.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(s.table), Item: toItem(ticket)})
	if err != nil {
		return dynamodbclient.Normalize(err, "save ticket")
	}

	return nil
}

// Find は、hash の ticket と、その失効の記録を強い一貫性で読みます。
// 無い、destination が違う、asOf 時点で期限切れ、または失効していれば ok=false です。
func (s *store) Find(
	ctx context.Context, hash realtime.TicketHash, destination realtime.StreamID, asOf time.Time,
) (realtime.StreamTicket, bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	out, err := s.c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		Key:            key(hash),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return realtime.StreamTicket{}, false, dynamodbclient.Normalize(err, "find ticket")
	}

	if len(out.Item) == 0 {
		return realtime.StreamTicket{}, false, nil
	}

	ticket, err := fromItem(out.Item)
	if err != nil {
		return realtime.StreamTicket{}, false, err
	}

	if ticket.Destination != destination || !asOf.Before(ticket.ExpiresAt) {
		return realtime.StreamTicket{}, false, nil
	}

	until, found, err := s.readRevokedUntil(ctx, ticket.Subject, ticket.Destination)
	if err != nil || (found && !ticket.IssuedAt.After(until)) {
		return realtime.StreamTicket{}, false, err
	}

	return ticket, true, nil
}

// Invalidate は、失効の記録を書きます。revoked_until が同じか新しい記録が既にあれば、それを残して成功します。
func (s *store) Invalidate(ctx context.Context, revocation realtime.TicketRevocation) error {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	_, err := s.c.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           aws.String(s.table),
		Item:                toRevocationItem(revocation),
		ConditionExpression: aws.String("attribute_not_exists(" + attrTicketHash + ") OR " + attrRevokedUntil + " < :until"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":until": nanosAttr(revocation.RevokedUntil),
		},
	})
	if err != nil && !dynamodbclient.IsConditionalCheckFailed(err) {
		return dynamodbclient.Normalize(err, "invalidate tickets")
	}

	return nil
}

// RevokedUntil は、subject × destination の失効の記録を強い一貫性で読みます。記録が無ければ ok=false です。
func (s *store) RevokedUntil(
	ctx context.Context, subject string, destination realtime.StreamID,
) (time.Time, bool, error) {
	ctx, endSpan := s.tracer.Start(ctx)
	defer endSpan()

	return s.readRevokedUntil(ctx, subject, destination)
}

// readRevokedUntil は、RevokedUntil の span を持たない本体です。
// 記録の形が崩れていて判定できない場合は ErrUnavailable です。
func (s *store) readRevokedUntil(
	ctx context.Context, subject string, destination realtime.StreamID,
) (time.Time, bool, error) {
	out, err := s.c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(s.table),
		Key:            key(revocationHash(subject, destination)),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return time.Time{}, false, dynamodbclient.Normalize(err, "find ticket revocation")
	}

	if len(out.Item) == 0 {
		return time.Time{}, false, nil
	}

	until, err := dynamodbclient.NumberAttr(out.Item, attrRevokedUntil, revocationItemKind)
	if err != nil {
		return time.Time{}, false, xerrors.Wrap(apperror.ErrUnavailable, "find ticket revocation: "+err.Error())
	}

	return time.Unix(0, until).UTC(), true, nil
}

// revocationHash は、失効の記録の key を返します。接頭辞が ticket の hash（16 進）との衝突を、
// subject の長さが連結すると同じになる組どうしの衝突を防ぎます。
func revocationHash(subject string, destination realtime.StreamID) realtime.TicketHash {
	sum := sha256.Sum256([]byte(strconv.Itoa(len(subject)) + ":" + subject + string(destination)))

	return realtime.TicketHash(revocationKeyPrefix + hex.EncodeToString(sum[:]))
}

func toRevocationItem(r realtime.TicketRevocation) map[string]types.AttributeValue {
	item := key(revocationHash(r.Subject, r.Destination))
	item[attrRevokedUntil] = nanosAttr(r.RevokedUntil)
	item[attrExpiresAt] = &types.AttributeValueMemberN{Value: strconv.FormatInt(r.ExpiresAt.Unix(), 10)}

	return item
}

func nanosAttr(t time.Time) *types.AttributeValueMemberN {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(t.UnixNano(), 10)}
}

func key(hash realtime.TicketHash) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{attrTicketHash: &types.AttributeValueMemberS{Value: string(hash)}}
}

// toItem は、ticket を item に写します。expires_at は epoch 秒（TTL 属性でもある）なので秒精度です。
func toItem(t realtime.StreamTicket) map[string]types.AttributeValue {
	item := key(t.Hash)
	item[attrSubject] = &types.AttributeValueMemberS{Value: t.Subject}
	item[attrDestination] = &types.AttributeValueMemberS{Value: string(t.Destination)}
	item[attrScope] = &types.AttributeValueMemberS{Value: t.Scope}
	item[attrInitialCursor] = &types.AttributeValueMemberN{Value: t.InitialCursor.String()}
	item[attrIssuedAt] = &types.AttributeValueMemberS{Value: t.IssuedAt.UTC().Format(time.RFC3339Nano)}
	item[attrExpiresAt] = &types.AttributeValueMemberN{Value: strconv.FormatInt(t.ExpiresAt.Unix(), 10)}

	return item
}

// fromItem は、item を ticket に戻します。
func fromItem(item map[string]types.AttributeValue) (realtime.StreamTicket, error) {
	cursor, err := dynamodbclient.NumberAttr(item, attrInitialCursor, itemKind)
	if err != nil {
		return realtime.StreamTicket{}, err
	}

	expires, err := dynamodbclient.NumberAttr(item, attrExpiresAt, itemKind)
	if err != nil {
		return realtime.StreamTicket{}, err
	}

	issuedAt, err := time.Parse(time.RFC3339Nano, dynamodbclient.StringAttr(item, attrIssuedAt))
	if err != nil {
		return realtime.StreamTicket{}, xerrors.Wrap(apperror.ErrInternal, "stream ticket item: issued_at is not a timestamp")
	}

	return realtime.StreamTicket{
		Hash:          realtime.TicketHash(dynamodbclient.StringAttr(item, attrTicketHash)),
		Subject:       dynamodbclient.StringAttr(item, attrSubject),
		Destination:   realtime.StreamID(dynamodbclient.StringAttr(item, attrDestination)),
		Scope:         dynamodbclient.StringAttr(item, attrScope),
		InitialCursor: realtime.Sequence(cursor),
		IssuedAt:      issuedAt,
		ExpiresAt:     time.Unix(expires, 0).UTC(),
	}, nil
}
