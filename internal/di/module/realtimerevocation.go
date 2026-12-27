package module

import "go.uber.org/fx"

// RealtimeRevocationModule は、購読の権利を失効させる経路（ucrealtime.AccessRevoker）だけを提供する fx.Module です。
// 受信側の runtime を持たない profile から失効させるときに使います。realtimeModule() と RealtimeAdapterModule() も
// 同じ型を提供するので、どちらとも同じ graph に結線してはいけません。
func RealtimeRevocationModule() fx.Option {
	return fx.Module("realtime_revocation",
		fx.Provide(
			provideRealtimeClient,
			provideStreamTicketStore,
			provideRealtimeFanout,
			provideRevocationNotifier,
			provideAccessRevoker,
		),
	)
}
