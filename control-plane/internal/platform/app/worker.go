package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/GentleKingson/ocservia/control-plane/internal/commandauth"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/enrollment"
	"github.com/GentleKingson/ocservia/control-plane/internal/operations"
	"github.com/GentleKingson/ocservia/control-plane/internal/ownersession"
	"github.com/GentleKingson/ocservia/control-plane/internal/platform/config"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportclient"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportevents"
	"github.com/GentleKingson/ocservia/control-plane/internal/trustserver"
)

func startWorker(life *lifecycle, cfg config.Config, build BuildInfo, backend postgres.Database, commandSigner *commandauth.Signer, operationService *operations.Service, logger *slog.Logger) (*transportevents.Service, func(), error) {
	if cfg.ControllerEndpointID == "" {
		return transportevents.New(backend, commandSigner), func() {}, nil
	}
	transport, err := transportclient.New(cfg.TransportSocket, cfg.TransportTimeout, cfg.TransportQueue, cfg.TransportUID, cfg.TransportGID)
	if err != nil {
		return nil, func() {}, fmt.Errorf("configure transport client: %w", err)
	}
	cleanup := func() { _ = transport.Close() }
	ownerSessions, err := ownersession.NewManager(backend, logger)
	if err != nil {
		return nil, cleanup, fmt.Errorf("configure connection owner sessions: %w", err)
	}
	operationWorker, err := operations.NewWorker(operationService, transport, logger)
	if err != nil {
		return nil, cleanup, fmt.Errorf("configure outbox worker: %w", err)
	}
	trustWorker, err := enrollment.NewTrustConvergenceWorker(backend, transport, logger)
	if err != nil {
		return nil, cleanup, fmt.Errorf("configure trust convergence worker: %w", err)
	}
	trust, err := trustserver.New(cfg.TrustSocket, trustserver.NewHandler(enrollment.NewWithOwnerSessions(backend, cfg.ControllerEndpointID, build.Version, commandSigner, ownerSessions), backend), cfg.TransportUID)
	if err != nil {
		return nil, cleanup, fmt.Errorf("configure trust server: %w", err)
	}
	life.trust = trust
	eventService := transportevents.NewWithCommandRecovery(backend, commandSigner, operationService, ownerSessions)
	life.start("watch owner transport", func(ctx context.Context) error { return ownerSessions.WatchTransport(ctx, transport) })
	life.start("serve trust UDS", func(context.Context) error { return trust.Serve() })
	life.start("run transport event worker", func(ctx context.Context) error { return transport.RunWatch(ctx, eventService, eventService) })
	life.start("run outbox worker", operationWorker.Run)
	life.start("run trust convergence worker", trustWorker.Run)
	return eventService, cleanup, nil
}
