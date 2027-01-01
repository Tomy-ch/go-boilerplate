//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package realtime

import (
	"context"
	"time"
)

// TicketHash は、ticket の生値を一方向 hash した保存形です。生値そのものは保存しません（ADR-0078）。
type TicketHash string

// StreamTicket は、subject が destination へ接続してよいことの記録です。
// 生値は client だけが持ち、店側は Hash で照合します。
type StreamTicket struct {
	// Hash は、ticket 生値の hash です。
	Hash TicketHash
	// Subject は、ticket を発行された認証済み subject です。
	Subject string
	// Destination は、接続してよい stream です。cursor はこの stream に対してだけ有効です。
	Destination StreamID
	// Scope は、feature が定めた権限の範囲（読み取り専用の識別子）です。機構は解釈しません。
	Scope string
	// InitialCursor は、cursor を持たずに接続したときの開始位置です。
	InitialCursor Sequence
	// IssuedAt は、発行時刻です。
	IssuedAt time.Time
	// ExpiresAt は、この ticket で新しい接続を始められる期限です。保存側が秒未満を保つとは限りません。
	ExpiresAt time.Time
}

// TicketRevocation は、subject × destination の失効の記録です。
type TicketRevocation struct {
	// Subject は、権利を失った subject です。
	Subject string
	// Destination は、購読できなくなった stream です。
	Destination StreamID
	// RevokedUntil は、無効にする発行時刻の上限です。この時刻ちょうどに発行された ticket も無効です。
	RevokedUntil time.Time
	// ExpiresAt は、記録を保持する期限です。
	ExpiresAt time.Time
}

// StreamGrant は、検証を通った ticket が接続に与える束縛です。生値は含まず、ticket と違い保存もされません。
// InitialCursor は開始位置であって認可の下限ではありません（design/realtime-delivery.md §2.3）。
type StreamGrant struct {
	// Subject は、ticket を発行された subject です。
	Subject string
	// Destination は、接続を許す stream です。
	Destination StreamID
	// Scope は、feature が ticket に与えた権限の範囲です。機構は解釈しません。
	Scope string
	// InitialCursor は、cursor 無しで接続したときの開始位置です。
	InitialCursor Sequence
	// IssuedAt は、ticket の発行時刻です。
	IssuedAt time.Time
}

// StreamTicketStore は、発行済み ticket の保存境界です。失敗は apperror sentinel で返します。
type StreamTicketStore interface {
	// Save は、ticket を保存します。同じ Hash への再保存は上書きです。
	Save(ctx context.Context, ticket StreamTicket) error
	// Find は、hash に対応する ticket を返します。無い、destination が違う、asOf 時点で ExpiresAt に達している、
	// または失効しているものは ok=false を返します（期限切れの掃除は保存側の都合であり、判定の正本ではありません）。
	// 失効を確かめられなければエラーを返しますが、それより前に ok=false と決まるものはエラーにしません。
	Find(ctx context.Context, hash TicketHash, destination StreamID, asOf time.Time) (StreamTicket, bool, error)
	// Invalidate は、revocation の subject × destination に RevokedUntil までに発行された ticket を無効にします。
	// 呼び出しの後に保存されたものも含みます。RevokedUntil が同じか新しい記録が既にあれば、それを残して成功します。
	Invalidate(ctx context.Context, revocation TicketRevocation) error
	// RevokedUntil は、subject × destination の失効の記録にある RevokedUntil を返します。記録が無ければ ok=false です。
	RevokedUntil(ctx context.Context, subject string, destination StreamID) (time.Time, bool, error)
}
