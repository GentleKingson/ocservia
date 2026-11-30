package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/GentleKingson/ocservia/control-plane/internal/audit"
	"github.com/GentleKingson/ocservia/control-plane/internal/auth"
	"github.com/GentleKingson/ocservia/control-plane/internal/certificates"
	"github.com/GentleKingson/ocservia/control-plane/internal/configplan"
	"github.com/GentleKingson/ocservia/control-plane/internal/database/postgres"
	"github.com/GentleKingson/ocservia/control-plane/internal/devsim"
	"github.com/GentleKingson/ocservia/control-plane/internal/enrollment"
	"github.com/GentleKingson/ocservia/control-plane/internal/eventstream"
	"github.com/GentleKingson/ocservia/control-plane/internal/operations"
	platformconfig "github.com/GentleKingson/ocservia/control-plane/internal/platform/config"
	"github.com/GentleKingson/ocservia/control-plane/internal/releasecatalog"
	"github.com/GentleKingson/ocservia/control-plane/internal/telemetry"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportclient"
	"github.com/GentleKingson/ocservia/control-plane/internal/transportevents"
	"github.com/GentleKingson/ocservia/control-plane/internal/useroperations"
	"github.com/GentleKingson/ocservia/control-plane/internal/userstate"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

type BuildInfo struct {
	Version                 string `json:"version"`
	Commit                  string `json:"commit"`
	RecommendedAgentVersion string `json:"recommended_agent_version,omitempty"`
}

type Server struct {
	http                *http.Server
	backend             postgres.Database
	build               BuildInfo
	logger              *slog.Logger
	accessLogger        *slog.Logger
	bodyLimit           int64
	requestTimeout      time.Duration
	devAuth             bool
	devAuthToken        string
	browserOrigin       string
	transportEvents     *transportevents.Service
	devSim              *devsim.Service
	localSimulator      bool
	operations          *operations.Service
	enrollment          *enrollment.Service
	transport           *transportclient.Client
	nodes               NodeReader
	releaseCatalog      *releasecatalog.Catalog
	auth                *auth.Service
	authProxies         []netip.Prefix
	breakGlassBudget    *authAdmission
	localLoginBudget    *authAdmission
	privdRegisterBudget *authAdmission
	authLogs            authLogState
	audit               *audit.Manager
	userstate           *userstate.Service
	userOperations      *useroperations.Service
	configPlans         ConfigPlans
	certificates        *certificates.Service
	eventStreamsMu      sync.Mutex
	eventConfig         eventstream.Config
	eventAdmission      *eventstream.Manager
	platformEvents      *eventstream.Hub
	operationEvents     *eventstream.Hub
	requestsMu          sync.Mutex
	requests            sync.WaitGroup
	stopping            bool
}

// HTTPConfig contains final HTTP values. EventStreams must be explicitly valid;
// callers wanting defaults should supply eventstream.DefaultConfig().
type HTTPConfig struct {
	Context            context.Context
	Address            string
	BodyLimit          int64
	RequestTimeout     time.Duration
	DevAuth            bool
	DevAuthToken       string
	LocalSimulator     bool
	BrowserOrigin      string
	AuthTrustedProxies []netip.Prefix
	EventStreams       eventstream.Config
}

// Modules is construction input only. Nil capabilities disable the optional feature, not its routes.
type Modules struct {
	AccessLogger    *slog.Logger
	Nodes           NodeReader
	ConfigPlans     ConfigPlans
	UserOperations  *useroperations.Service
	Certificates    *certificates.Service
	Operations      *operations.Service
	ReleaseCatalog  *releasecatalog.Catalog
	UserState       *userstate.Service
	Enrollment      *enrollment.Service
	Transport       *transportclient.Client
	TransportEvents *transportevents.Service
	DevSim          *devsim.Service
}

type Authorization struct {
	Authentication *auth.Service
	Audit          *audit.Manager
}

// NewServer completes module and SSE construction before registering routes.
// It owns partial HTTP resources until success; the caller then owns Shutdown.
func NewServer(config HTTPConfig, backend postgres.Database, build BuildInfo, logger *slog.Logger, modules Modules, authorization Authorization) (*Server, error) {
	if err := config.EventStreams.Validate(); err != nil {
		return nil, fmt.Errorf("configure SSE admission: %w", err)
	}
	if service, ok := modules.Nodes.(*telemetry.Service); ok && service == nil {
		modules.Nodes = nil
	}
	if service, ok := modules.ConfigPlans.(*configplan.Service); ok && service == nil {
		modules.ConfigPlans = nil
	}
	if modules.AccessLogger == nil {
		modules.AccessLogger = logger
	}
	s := &Server{
		accessLogger: modules.AccessLogger,
		backend:      backend, build: build, logger: logger, bodyLimit: config.BodyLimit,
		requestTimeout: config.RequestTimeout, devAuth: config.DevAuth, devAuthToken: config.DevAuthToken,
		auth: authorization.Authentication, audit: authorization.Audit,
		nodes: modules.Nodes, configPlans: modules.ConfigPlans,
		userOperations: modules.UserOperations, certificates: modules.Certificates,
		operations: modules.Operations, releaseCatalog: modules.ReleaseCatalog, userstate: modules.UserState,
		enrollment: modules.Enrollment, transport: modules.Transport,
		transportEvents: modules.TransportEvents, devSim: modules.DevSim, localSimulator: config.LocalSimulator,
		authProxies: append([]netip.Prefix(nil), config.AuthTrustedProxies...),
	}
	if config.BrowserOrigin != "" {
		normalized, ok := platformconfig.NormalizeBrowserOrigin(config.BrowserOrigin)
		if ok {
			s.browserOrigin = normalized
		} else {
			logger.Warn("ignoring unparseable browser origin", "origin_length", len(config.BrowserOrigin))
		}
	}
	s.breakGlassBudget = newAuthAdmission(5, 0, 4)
	s.localLoginBudget = newAuthAdmission(5, 120, 4)
	s.privdRegisterBudget = newAuthAdmission(30, 120, 4)
	if err := s.initEventStreams(config.EventStreams); err != nil {
		return nil, fmt.Errorf("configure SSE admission: %w", err)
	}
	mux := http.NewServeMux()
	routes := &methodRegistrar{mux: mux, paths: make(map[string]map[string]http.HandlerFunc)}
	s.registerRoutes(routes)
	routes.register()
	handler := s.requestContext(s.limitBody(s.timeout(routePaths(mux))))
	// Bound request reads without a global write deadline that would end SSE streams.
	s.http = &http.Server{Addr: config.Address, Handler: otelhttp.NewHandler(handler, "http.server"), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	if config.Context != nil {
		s.http.BaseContext = func(net.Listener) context.Context { return config.Context }
	}
	return s, nil
}

func (s *Server) ListenAndServe() error {
	err := s.http.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.requestsMu.Lock()
	s.stopping = true
	s.requestsMu.Unlock()
	s.closeEventStreams()
	err := s.http.Shutdown(ctx)
	if err != nil {
		err = errors.Join(err, s.http.Close())
	}
	done := make(chan struct{})
	go func() { s.requests.Wait(); close(done) }()
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}
