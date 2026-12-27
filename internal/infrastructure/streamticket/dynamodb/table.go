// Package dynamodb は、StreamTicket 境界（realtime.StreamTicketStore）の DynamoDB 実装を提供します。
// partition key は ticket の hash で、接続時の照合は key 1 発の強い一貫性の読み取りです。
// subject × destination の失効は、同じ table に置く 1 件の記録で表し、照合のたびに強い一貫性で読みます。
package dynamodb

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"go-boilerplate/internal/infrastructure/dynamodbclient"
)

// item の属性名。
const (
	attrTicketHash    = "ticket_hash"
	attrSubject       = "subject"
	attrDestination   = "destination"
	attrScope         = "scope"
	attrInitialCursor = "initial_cursor"
	attrIssuedAt      = "issued_at"
	attrExpiresAt     = "expires_at"
	attrRevokedUntil  = "revoked_until"
)

// TableSpec は、StreamTicket table の定義を返します（one-shot の初期化と contract test が使います）。
func TableSpec(name string) dynamodbclient.TableSpec {
	return dynamodbclient.TableSpec{
		Name: name,
		Attributes: []types.AttributeDefinition{
			{AttributeName: aws.String(attrTicketHash), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String(attrTicketHash), KeyType: types.KeyTypeHash},
		},
		TTLAttribute: attrExpiresAt,
	}
}
