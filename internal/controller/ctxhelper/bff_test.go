package ctxhelper

import (
	"testing"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/usecase/boundary/signin"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithBFF(t *testing.T) {
	t.Parallel()
	ctx := WithBFF(t.Context())
	_, err := RequireBFF(ctx)
	require.ErrorIs(t, err, apperror.ErrUnauthenticated)
}

func TestSetBFF(t *testing.T) {
	t.Parallel()
	caller := signin.Caller{Issuer: "issuer", Subject: "caller"}
	assert.False(t, SetBFF(t.Context(), caller))
	ctx := WithBFF(t.Context())
	assert.False(t, SetBFF(ctx, signin.Caller{Issuer: "issuer"}))
	assert.False(t, SetBFF(ctx, signin.Caller{Subject: "caller"}))
	assert.True(t, SetBFF(ctx, caller))
}

func TestRequireBFF(t *testing.T) {
	t.Parallel()
	_, err := RequireBFF(t.Context())
	require.ErrorIs(t, err, apperror.ErrUnauthenticated)
	ctx := WithBFF(t.Context())
	caller := signin.Caller{Issuer: "issuer", Subject: "caller"}
	require.True(t, SetBFF(ctx, caller))
	got, err := RequireBFF(ctx)
	require.NoError(t, err)
	assert.Equal(t, caller, got)
}
