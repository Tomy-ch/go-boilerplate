package dynamodb

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
)

func TestTableSpec(t *testing.T) {
	t.Parallel()

	spec := TableSpec("realtime_event_log_test")
	assert.Equal(t, "realtime_event_log_test", spec.Name)
	assert.Equal(t, attrExpiresAt, spec.TTLAttribute)
	assert.Equal(t, types.KeyTypeHash, spec.KeySchema[0].KeyType)
	assert.Equal(t, attrStreamID, aws.ToString(spec.KeySchema[0].AttributeName))
	assert.Equal(t, types.KeyTypeRange, spec.KeySchema[1].KeyType)
	assert.Equal(t, attrSequence, aws.ToString(spec.KeySchema[1].AttributeName))
}
