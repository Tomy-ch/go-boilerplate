package sqs

import (
	"context"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/infrastructure/awsclient"
	"go-boilerplate/pkg/xerrors"
)

// normalizeError は、SQS/AWS のエラーを apperror センチネルへ正規化します。
// broker 由来のエラーは一時的（リトライ可能）とみなし ErrUnavailable に寄せます。文は awsclient.SafeError を通します。
func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	if xerrors.Is(err, context.Canceled) {
		return xerrors.Join(apperror.ErrCanceled, awsclient.SafeError(err))
	}
	return xerrors.Join(apperror.ErrUnavailable, awsclient.SafeError(err))
}
