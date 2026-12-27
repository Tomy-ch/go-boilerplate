package stream

import (
	"context"

	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

// RevocationReconciler は、registry が保持する接続を失効の記録と照合し、失効した接続だけを閉じます。
// 並行には呼べません。
type RevocationReconciler struct {
	registry *Registry
	checker  ucrealtime.RevocationChecker
	// pending は、まだ照合できていない接続です。
	pending map[uint64]*connection
}

// NewRevocationReconciler は、RevocationReconciler を生成します。
func NewRevocationReconciler(registry *Registry, checker ucrealtime.RevocationChecker) *RevocationReconciler {
	return &RevocationReconciler{registry: registry, checker: checker}
}

// Begin は、いま索引に載っている接続を照合の対象にします。前回の照合の残りは捨てます。
func (r *RevocationReconciler) Begin() {
	r.pending = r.registry.snapshot()
}

// Reconcile は、対象の接続を照合し、失効した ticket の接続を STOP で閉じます。
// 記録を読めなかった接続は、閉じずに対象に残します。
func (r *RevocationReconciler) Reconcile(ctx context.Context) error {
	targets := r.targets()
	if len(targets) == 0 {
		return nil
	}

	statuses, err := r.checker.Check(ctx, targets)
	for id, conn := range r.pending {
		status, ok := statuses[revocationTarget(conn)]
		if !ok {
			continue
		}

		if status.Covers(conn.issuedAt) {
			conn.closeWith(stopControl(), closeReasonRevoked)
		}

		delete(r.pending, id)
	}

	return err
}

// targets は、対象の接続の subject × destination を重複なく返します。既に閉じた接続は対象から外します。
func (r *RevocationReconciler) targets() []ucrealtime.RevocationTarget {
	seen := make(map[ucrealtime.RevocationTarget]struct{}, len(r.pending))
	targets := make([]ucrealtime.RevocationTarget, 0, len(r.pending))

	for id, conn := range r.pending {
		if conn.closed() {
			delete(r.pending, id)

			continue
		}

		target := revocationTarget(conn)
		if _, ok := seen[target]; ok {
			continue
		}

		seen[target] = struct{}{}
		targets = append(targets, target)
	}

	return targets
}

func revocationTarget(conn *connection) ucrealtime.RevocationTarget {
	return ucrealtime.RevocationTarget{Subject: conn.subject, Destination: conn.stream}
}
