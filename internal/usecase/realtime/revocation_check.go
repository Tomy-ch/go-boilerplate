//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package realtime

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	"go-boilerplate/pkg/xerrors"
)

// revocationCheckConcurrency は、失効の記録を同時に読む本数の上限です。
const revocationCheckConcurrency = 16

// RevocationTarget は、失効を確かめる subject × destination の組です。
type RevocationTarget struct {
	Subject     string
	Destination rt.StreamID
}

// RevocationStatus は、1 つの組について読み取れた失効の状態です。ゼロ値は「失効の記録が無い」を表します。
type RevocationStatus struct {
	// Revoked は、失効の記録が在るかどうかです。
	Revoked bool
	// Until は、無効になる発行時刻の上限です。この時刻ちょうどを含みます。
	Until time.Time
}

// RevocationChecker は、失効の記録をまとめて読みます。
type RevocationChecker interface {
	// Check は、targets の失効の状態を読み、読めた組から順に、ほかの組を待たず settle へ渡します。
	// settle は並行には呼びません。読めなかった組は渡さず、1 つでもあればエラーを返します。
	Check(ctx context.Context, targets []RevocationTarget, settle func(RevocationTarget, RevocationStatus)) error
}

type revocationChecker struct {
	tickets rt.StreamTicketStore
	tracer  observability.LayerTracer
}

// NewRevocationChecker は、RevocationChecker を生成します。
func NewRevocationChecker(tickets rt.StreamTicketStore, tf observability.TracerFactory) RevocationChecker {
	return &revocationChecker{tickets: tickets, tracer: tf.Usecase()}
}

// Covers は、issuedAt に発行された ticket が失効しているかを返します。
func (s RevocationStatus) Covers(issuedAt time.Time) bool {
	return s.Revoked && !issuedAt.After(s.Until)
}

func (c *revocationChecker) Check(
	ctx context.Context, targets []RevocationTarget, settle func(RevocationTarget, RevocationStatus),
) error {
	ctx, endSpan := c.tracer.Start(ctx)
	defer endSpan()

	var (
		mu      sync.Mutex
		settled int
		group   errgroup.Group
	)
	group.SetLimit(revocationCheckConcurrency)

	for _, target := range targets {
		group.Go(func() error {
			if err := ctx.Err(); err != nil {
				return xerrors.Join(apperror.ErrCanceled, err)
			}

			until, revoked, err := c.tickets.RevokedUntil(ctx, target.Subject, target.Destination)
			if err != nil {
				return err
			}

			mu.Lock()
			defer mu.Unlock()

			settle(target, RevocationStatus{Revoked: revoked, Until: until})
			settled++

			return nil
		})
	}

	if err := group.Wait(); err != nil {
		return xerrors.Wrap(err,
			fmt.Sprintf("check revocations: %d of %d unread", len(targets)-settled, len(targets)))
	}

	return nil
}
