package dao

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestColumnLookupName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "primary_owner__id", ColumnLookupName("PrimaryOwner__id"))
}
