package stream

import (
	"context"
	"slices"

	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

// RevocationReconciler は、registry が保持する接続を失効の記録と照合し、失効した接続だけを閉じます。
// 並行には呼べません。
type RevocationReconciler struct {
	registry *Registry
	checker  ucrealtime.RevocationChecker
	// pending は、まだ照合できていない接続です。
	pending map[ucrealtime.RevocationTarget][]*connection
}

// NewRevocationReconciler は、RevocationReconciler を生成します。
func NewRevocationReconciler(registry *Registry, checker ucrealtime.RevocationChecker) *RevocationReconciler {
	return &RevocationReconciler{registry: registry, checker: checker}
}

// Begin は、いま索引に載っている接続を照合の対象にします。前回の照合の残りは捨てます。
func (r *RevocationReconciler) Begin() {
	r.pending = map[ucrealtime.RevocationTarget][]*connection{}

	for _, conn := range r.registry.snapshot() {
		target := ucrealtime.RevocationTarget{Subject: conn.subject, Destination: conn.stream}
		r.pending[target] = append(r.pending[target], conn)
	}
}

// Reconcile は、対象の接続を照合し、失効した ticket の接続を STOP で閉じます。
// 記録を読めなかった接続は、閉じずに対象に残します。
func (r *RevocationReconciler) Reconcile(ctx context.Context) error {
	targets := r.targets()
	if len(targets) == 0 {
		return nil
	}

	return r.checker.Check(ctx, targets, r.settle)
}

// targets は、照合の残る subject × destination を返します。既に閉じた接続は対象から外します。
func (r *RevocationReconciler) targets() []ucrealtime.RevocationTarget {
	targets := make([]ucrealtime.RevocationTarget, 0, len(r.pending))

	for target, conns := range r.pending {
		open := slices.DeleteFunc(conns, (*connection).closed)
		if len(open) == 0 {
			delete(r.pending, target)

			continue
		}

		r.pending[target] = open
		targets = append(targets, target)
	}

	return targets
}

// settle は、target の接続のうち失効したものを閉じ、target を対象から外します。
func (r *RevocationReconciler) settle(target ucrealtime.RevocationTarget, status ucrealtime.RevocationStatus) {
	for _, conn := range r.pending[target] {
		if status.Covers(conn.issuedAt) {
			conn.closeWith(stopControl(), closeReasonRevoked)
		}
	}

	delete(r.pending, target)
}
