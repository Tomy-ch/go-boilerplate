package module

import (
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"go-boilerplate/internal/config"
	oapiauth "go-boilerplate/internal/controller/httpstack/oapi/auth"
	streamauth "go-boilerplate/internal/controller/stream/auth"
	"go-boilerplate/internal/infrastructure/eventlog"
	"go-boilerplate/internal/infrastructure/instancelease"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	rt "go-boilerplate/internal/usecase/boundary/realtime"
	ucrealtime "go-boilerplate/internal/usecase/realtime"
)

func provideEventLogStore(
	c *awsdynamodb.Client,
	cfg config.RealtimeConfig,
	tf observability.TracerFactory,
) rt.EventLogStore {
	return eventlog.New(c, cfg.EventLogTable(), tf)
}

func provideInstanceLeaseStore(
	c *awsdynamodb.Client,
	cfg config.RealtimeConfig,
	tf observability.TracerFactory,
) rt.InstanceLeaseStore {
	return instancelease.New(c, cfg.InstanceLeaseTable(), tf)
}

// provideReplayer は、接続が cursor より後ろを読むための Replayer を組み立てます。
func provideReplayer(log rt.EventLogStore, tf observability.TracerFactory) ucrealtime.Replayer {
	return ucrealtime.NewReplayer(log, tf)
}

func provideCursorValidator(
	log rt.EventLogStore,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.CursorValidator {
	return ucrealtime.NewCursorValidator(log, clk, tf)
}

func provideTicketVerifier(
	store rt.StreamTicketStore,
	clk clock.Clock,
	tf observability.TracerFactory,
) ucrealtime.TicketVerifier {
	return ucrealtime.NewTicketVerifier(store, clk, tf)
}

// provideStreamTicketScheme は、query の stream ticket を検証する認証器を oapi/auth の scheme group へ出します。
func provideStreamTicketScheme(verifier ucrealtime.TicketVerifier) oapiauth.SchemeAuthenticator {
	return streamauth.New(verifier)
}
