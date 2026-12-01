package server

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/constants"
	"github.com/eval-hub/eval-hub/internal/eval_hub/evalcards"
	"github.com/eval-hub/eval-hub/internal/eval_hub/executioncontext"
	generationservice "github.com/eval-hub/eval-hub/internal/eval_hub/generation/service"
	"github.com/eval-hub/eval-hub/internal/eval_hub/handlers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/httpwrappers"
	"github.com/eval-hub/eval-hub/internal/eval_hub/messages"
	"github.com/eval-hub/eval-hub/internal/eval_hub/mlflow"
	"github.com/eval-hub/eval-hub/internal/eval_hub/oci"
	"github.com/eval-hub/eval-hub/internal/servingtls"
	"github.com/eval-hub/eval-hub/pkg/mlflowclient"
	"github.com/go-playground/validator/v10"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Server struct {
	httpServer             *http.Server
	port                   int
	logger                 *slog.Logger
	serviceConfig          *config.Config
	storage                abstractions.Storage
	validate               *validator.Validate
	runtime                abstractions.Runtime
	mlflowClient           *mlflowclient.Client
	mlflowWorkspace        *mlflow.WorkspaceSupport
	resultsExporter        evalcards.ResultsExporter
	bundlePublisherFactory oci.BundlePublisherFactory
	ociCleanup             func()
	generation             *generationservice.Service
}

func (s *Server) isOTELEnabled() bool {
	return (s.serviceConfig != nil) && s.serviceConfig.IsOTELEnabled()
}

// NewServer creates a new HTTP server instance with the provided logger and configuration.
// The server uses standard library net/http.ServeMux for routing without a web framework.
//
// The server implements the routing pattern where:
//   - Basic handlers (health, status, OpenAPI) receive http.ResponseWriter, *http.Request
//   - Evaluation-related handlers receive *ExecutionContext, http.ResponseWriter, *http.Request
//   - ExecutionContext is created at the route level before calling handlers
//   - Routes manually switch on HTTP method in handler functions
//
// Per-route handlers are wrapped with otelhttp when OTEL is enabled; semconv HTTP
// request count and active-request metrics are recorded by HTTPMetricsMiddleware.
// Prometheus /metrics uses the OTEL Prometheus reader when otel.enable_metrics and
// prometheus.enabled are set.
//
// Parameters:
//   - logger: The structured logger for the server
//   - serviceConfig: The service configuration containing port and other settings
//
// Returns:
//   - *Server: A configured server instance
//   - error: An error if logger or serviceConfig is nil
func NewServer(logger *slog.Logger,
	serviceConfig *config.Config,
	storage abstractions.Storage,
	validate *validator.Validate,
	runtime abstractions.Runtime,
	mlflowClient *mlflowclient.Client,
	mlflowWorkspace *mlflow.WorkspaceSupport,
) (*Server, error) {

	if logger == nil {
		return nil, fmt.Errorf("logger is required for the server")
	}
	if (serviceConfig == nil) || (serviceConfig.Service == nil) {
		return nil, fmt.Errorf("service config is required for the server")
	}
	if storage == nil {
		return nil, fmt.Errorf("storage is required for the server")
	}
	if validate == nil {
		return nil, fmt.Errorf("validator is required for the server")
	}

	ociEvalCardFactory, ociBundleFactory, ociCleanup := newOCIPublisherFactories(logger, serviceConfig)
	resultsExporter := evalcards.NewManager(logger, evalcards.ManagerConfig{
		MLFlowClient:           mlflowClient,
		MLFlowWorkspaceSupport: mlflowWorkspace,
		OCIPublisherFactory:    ociEvalCardFactory,
		OCIPushTimeout:         serviceConfig.EffectiveOCIPushTimeout(),
	})

	// Admission stays unavailable until guardrail integration supplies a readiness check.
	generation := generationservice.NewService(storage, runtime, serviceConfig.Generation, logger, nil)
	return &Server{
		port:                   serviceConfig.Service.Port,
		logger:                 logger,
		serviceConfig:          serviceConfig,
		storage:                storage,
		validate:               validate,
		runtime:                runtime,
		mlflowClient:           mlflowClient,
		mlflowWorkspace:        mlflowWorkspace,
		resultsExporter:        resultsExporter,
		bundlePublisherFactory: ociBundleFactory,
		ociCleanup:             ociCleanup,
		generation:             generation,
	}, nil
}

func (s *Server) GetPort() int {
	return s.port
}

// LoggerWithRequest enhances a logger with request-specific fields for distributed
// tracing and structured logging. This function is called when creating an ExecutionContext
// to automatically enrich all log entries for a given HTTP request with consistent metadata.
//
// The enhanced logger includes the following fields (when available):
//   - request_id: Extracted from X-Global-Transaction-Id header, or auto-generated UUID if missing
//   - method: HTTP method (GET, POST, etc.)
//   - uri: Request path (from URL.Path or RequestURI)
//   - user_agent: Client user agent from User-Agent header
//   - remote_addr: Client IP address
//   - remote_user: Authenticated user from X-User header (kube-rbac-proxy), URL user info, or Remote-User header
//   - referer: HTTP referer header
//
// This enables correlating logs across services using the request_id and provides
// comprehensive request context in all log entries.
//
// Parameters:
//   - logger: The base logger to enhance
//   - r: The HTTP request to extract fields from
//
// Returns:
//   - *slog.Logger: A new logger instance with request-specific fields attached
func (s *Server) loggerWithRequest(r *http.Request) (string, *slog.Logger) {
	requestID := r.Header.Get(TransactionIDHeader)
	if requestID == "" {
		requestID = uuid.New().String() // generate a UUID if not present
	}

	enhancedLogger := s.logger.With(constants.LogRequestID, requestID)

	// Extract and add HTTP method and URI if they exist
	method := r.Method
	if method != "" {
		enhancedLogger = enhancedLogger.With(constants.LogMethod, method)
	}

	uri := ""
	if r.URL != nil {
		uri = r.URL.Path
	}
	if uri == "" {
		uri = r.RequestURI
	}
	if uri != "" {
		if r.URL.RawQuery != "" {
			uri = fmt.Sprintf("%s?%s", uri, r.URL.RawQuery)
		}
		enhancedLogger = enhancedLogger.With(constants.LogURI, uri)
	}

	// Extract and add HTTP request fields to logger if they exist
	userAgent := r.Header.Get("User-Agent")
	if userAgent != "" {
		enhancedLogger = enhancedLogger.With(constants.LogUserAgent, userAgent)
	}

	remoteAddr := r.RemoteAddr
	if remoteAddr != "" {
		enhancedLogger = enhancedLogger.With(constants.LogRemoteAddr, remoteAddr)
	}

	// Extract remote_user from X-User (kube-rbac-proxy), URL user info, or Remote-User header
	remoteUser := r.Header.Get(UserHeader)
	if remoteUser == "" && r.URL != nil && r.URL.User != nil {
		remoteUser = r.URL.User.Username()
	}
	if remoteUser == "" {
		remoteUser = r.Header.Get("Remote-User")
	}
	if remoteUser != "" {
		enhancedLogger = enhancedLogger.With(constants.LogRemoteUser, remoteUser)
	}

	referer := r.Header.Get("Referer")
	if referer != "" {
		enhancedLogger = enhancedLogger.With(constants.LogReferer, referer)
	}

	return requestID, enhancedLogger
}

func (s *Server) newRequestWrapper(w http.ResponseWriter, r *http.Request) httpwrappers.RequestWrapper {
	return NewRequestWrapper(w, r, s.serviceConfig.Service.EffectiveMaxRequestBodyBytes())
}

func (s *Server) handleFunc(router *http.ServeMux, pattern string, handler func(http.ResponseWriter, *http.Request)) {
	s.handle(router, pattern, http.HandlerFunc(handler))
}

func spanNameFormatter(operation string, r *http.Request) string {
	if route, ok := collectionSubresourceRoute(r.URL.Path); ok {
		operation = route
	}
	return fmt.Sprintf("%s %s", r.Method, operation)
}

func (s *Server) handle(router *http.ServeMux, pattern string, handler http.Handler) {
	if s.isOTELEnabled() {
		handler = otelhttp.NewHandler(handler, pattern, otelhttp.WithSpanNameFormatter(spanNameFormatter))
		if pattern == collectionSubresourceRoutePattern {
			handler = collectionSubresourcePatternMiddleware(handler)
		}
		s.logger.Info("Enabled OTEL handler", "pattern", pattern)
	}
	router.Handle(pattern, handler)
	s.logger.Info("Registered API", "pattern", pattern)
}

func (s *Server) setupHealthRoutes(h *handlers.Handlers, router *http.ServeMux) {
	// /api/v1/health is unauthenticated (no identity headers) so it can be used for probes.
	// Build/version metadata is not included; that belongs on a future /api/v1/version API.
	s.handleFunc(router, "/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		switch req.Method() {
		case http.MethodGet:
			h.HandleHealth(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupInfoRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/info", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch req.Method() {
		case http.MethodGet:
			h.HandleGetInfo(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupEvaluationJobsRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/evaluations/jobs", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			h.HandleCreateEvaluation(ctx, req, resp)
		case http.MethodGet:
			h.HandleListEvaluations(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupPostProcessingRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/evaluations/post-processing", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			h.HandleCreatePostProcessing(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/post-processing/{%s}", constants.PathParameterPostProcessingID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.HandleGetPostProcessing(ctx, req, resp)
		case http.MethodDelete:
			h.HandleDeletePostProcessing(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupEvaluationJobLogsRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/jobs/{%s}/benchmarks/{%s}/logs", constants.PathParameterJobID, constants.PathParameterBenchmarkIndex), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.extendWriteDeadlineForLogStream(w)
			h.HandleGetEvaluationBenchmarkLogs(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})

	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/jobs/{%s}/logs", constants.PathParameterJobID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.extendWriteDeadlineForLogStream(w)
			h.HandleGetEvaluationJobLogs(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

// extendWriteDeadlineForLogStream extends the HTTP write deadline for log
// streaming routes so the server WriteTimeout does not kill long-running
// log streams before LogStreamTimeout expires.
func (s *Server) extendWriteDeadlineForLogStream(w http.ResponseWriter) {
	timeout := s.serviceConfig.Service.EffectiveLogStreamTimeout()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(timeout + 30*time.Second))
}

func (s *Server) setupEvaluationJobEventsRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/jobs/{%s}/events", constants.PathParameterJobID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			h.HandleUpdateEvaluation(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupEvaluationJobRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/jobs/{%s}", constants.PathParameterJobID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.HandleGetEvaluation(ctx, req, resp)
		case http.MethodDelete:
			h.HandleCancelEvaluation(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupCollectionsRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/evaluations/collections", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			h.HandleCreateCollection(ctx, req, resp)
		case http.MethodGet:
			h.HandleListCollections(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupCollectionRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/collections/{%s}", constants.PathParameterCollectionID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.HandleGetCollection(ctx, req, resp)
		case http.MethodPut:
			h.HandleUpdateCollection(ctx, req, resp)
		case http.MethodPatch:
			h.HandlePatchCollection(ctx, req, resp)
		case http.MethodDelete:
			h.HandleDeleteCollection(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupCollectionGenerationRoutes(h *handlers.CollectionGenerationHandlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/evaluations/collections/generation", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodPost:
			h.HandleCreateCollectionGeneration(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})

}

// setupCollectionSubresourceRoutes dispatches collection clone and generation
// resource requests from one pattern. Their path shapes overlap at
// /collections/generation/clones, so registering them separately makes ServeMux
// reject the route table as ambiguous.
func (s *Server) setupCollectionSubresourceRoutes(h *handlers.Handlers, generation *handlers.CollectionGenerationHandlers, router *http.ServeMux) {
	pattern := collectionSubresourceRoutePattern
	s.handleFunc(router, pattern, func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		collectionID := r.PathValue(constants.PathParameterCollectionID)
		subresourceID := r.PathValue("id")
		methodNotAllowed := func() {
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
		switch r.Method {
		case http.MethodPost:
			if collectionID == "generation" {
				methodNotAllowed()
				return
			}
			if subresourceID == "clones" {
				h.HandleCloneCollection(ctx, req, resp)
				return
			}
			http.NotFound(w, r)
		case http.MethodGet:
			if collectionID == "generation" {
				generation.HandleGetCollectionGeneration(ctx, req, resp)
				return
			}
			if subresourceID == "clones" {
				methodNotAllowed()
				return
			}
			http.NotFound(w, r)
		case http.MethodDelete:
			if collectionID == "generation" {
				generation.HandleDeleteCollectionGeneration(ctx, req, resp)
				return
			}
			if subresourceID == "clones" {
				methodNotAllowed()
				return
			}
			http.NotFound(w, r)
		default:
			if collectionID == "generation" || subresourceID == "clones" {
				methodNotAllowed()
				return
			}
			http.NotFound(w, r)
		}
	})
}

func (s *Server) setupProvidersRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/api/v1/evaluations/providers", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.HandleListProviders(ctx, req, resp)
		case http.MethodPost:
			h.HandleCreateProvider(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupProviderRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, fmt.Sprintf("/api/v1/evaluations/providers/{%s}", constants.PathParameterProviderID), func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		if !s.canContinueRequest(ctx, resp) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.HandleGetProvider(ctx, req, resp)
		case http.MethodPut:
			h.HandleUpdateProvider(ctx, req, resp)
		case http.MethodPatch:
			h.HandlePatchProvider(ctx, req, resp)
		case http.MethodDelete:
			h.HandleDeleteProvider(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupOpenAPIRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		switch r.Method {
		case http.MethodGet:
			h.HandleOpenAPI(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}
	})
}

func (s *Server) setupDocsRoutes(h *handlers.Handlers, router *http.ServeMux) {
	s.handleFunc(router, "/docs", func(w http.ResponseWriter, r *http.Request) {
		ctx := s.newExecutionContext(r)
		resp := NewRespWrapper(w, ctx)
		req := s.newRequestWrapper(w, r)
		switch r.Method {
		case http.MethodGet:
			h.HandleDocs(ctx, req, resp)
		default:
			resp.ErrorWithMessageCode(ctx.RequestID, messages.MethodNotAllowed, "Method", req.Method(), "Api", req.URI())
		}

	})
}

func (s *Server) canContinueRequest(ctx *executioncontext.ExecutionContext, resp RespWrapper) bool {
	if !s.serviceConfig.RequiresIdentityHeaders() {
		return true
	}
	if ctx.Tenant == "" {
		resp.ErrorWithMessageCode(ctx.RequestID, messages.MissingTenantHeader, "Header", TenantHeader)
		return false
	}
	if ctx.User == "" {
		resp.ErrorWithMessageCode(ctx.RequestID, messages.MissingUserHeader, "Header", UserHeader)
		return false
	}
	return true
}

func (s *Server) setupRoutes() (http.Handler, error) {
	router := http.NewServeMux()
	h := handlers.New(s.storage, s.validate, s.runtime, s.mlflowClient, s.mlflowWorkspace, s.serviceConfig, s.resultsExporter, s.bundlePublisherFactory)
	generation := handlers.NewCollectionGenerationHandlers(s.generation)

	// Health
	s.setupHealthRoutes(h, router)
	s.setupInfoRoutes(h, router)

	// Evaluation jobs endpoints
	s.setupEvaluationJobsRoutes(h, router)
	s.setupPostProcessingRoutes(h, router)
	s.setupEvaluationJobLogsRoutes(h, router)
	s.setupEvaluationJobEventsRoutes(h, router)
	s.setupEvaluationJobRoutes(h, router)

	// Collections endpoints
	s.setupCollectionsRoutes(h, router)
	s.setupCollectionRoutes(h, router)
	s.setupCollectionGenerationRoutes(generation, router)
	s.setupCollectionSubresourceRoutes(h, generation, router)

	// Providers endpoints
	s.setupProvidersRoutes(h, router)
	s.setupProviderRoutes(h, router)

	// OpenAPI documentation endpoints
	s.setupOpenAPIRoutes(h, router)

	s.setupDocsRoutes(h, router)

	// Prometheus metrics endpoint: in cluster mode, /metrics is served by the
	// dedicated MetricsServer on a separate port. In local mode, also serve it
	// here for development convenience and FVT compatibility.
	prometheusEnabled := s.serviceConfig.IsPrometheusEnabled()
	if prometheusEnabled && s.serviceConfig.Service.LocalMode {
		router.Handle("/metrics", promhttp.Handler())
		s.logger.Info("Registered API (local mode)", "pattern", "/metrics")
	}

	// Enable CORS in local mode only (for development/testing)
	handler := http.Handler(router)
	if s.serviceConfig.Service.LocalMode {
		handler = CorsMiddleware(handler, s.serviceConfig)
	}

	handler = HTTPMetricsMiddleware(handler, s.serviceConfig.IsOTELMetricsEnabled(), s.logger)

	return handler, nil
}

// SetupRoutes exposes the route setup for testing
func (s *Server) SetupRoutes() (http.Handler, error) {
	return s.setupRoutes()
}

func (s *Server) Start() error {
	if err := s.serviceConfig.Service.ValidateHTTPConfig(); err != nil {
		return err
	}
	if err := s.serviceConfig.Service.ValidateTLSConfig(); err != nil {
		return err
	}

	serverTLS, err := servingtls.FromEnv(s.serviceConfig.Service.TLSCertFile, s.serviceConfig.Service.TLSKeyFile)
	if err != nil {
		return err
	}
	handler, err := s.setupRoutes()
	if err != nil {
		return err
	}
	host := s.serviceConfig.Service.Host
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(s.port))
	s.httpServer = &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadTimeout:       s.serviceConfig.Service.EffectiveReadTimeout(),
		ReadHeaderTimeout: s.serviceConfig.Service.EffectiveReadHeaderTimeout(),
		WriteTimeout:      s.serviceConfig.Service.EffectiveWriteTimeout(),
		IdleTimeout:       s.serviceConfig.Service.EffectiveIdleTimeout(),
		MaxHeaderBytes:    s.serviceConfig.Service.EffectiveMaxHeaderBytes(),
		TLSConfig:         serverTLS,
	}

	tlsEnabled := serverTLS != nil
	s.logger.Info("API Server starting", "addr", addr, "tls", tlsEnabled)

	if tlsEnabled {
		err = s.httpServer.ListenAndServeTLS("", "")
	} else {
		err = s.httpServer.ListenAndServe()
	}

	if err == http.ErrServerClosed {
		s.logger.Info("API Server closed gracefully")
		return &ServerClosedError{}
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("Shutting down API server gracefully...")
	if s.ociCleanup != nil {
		s.ociCleanup()
	}
	return s.httpServer.Shutdown(ctx)
}

type ServerClosedError struct {
}

func (e *ServerClosedError) Error() string {
	return "API Server closed"
}

func (e *ServerClosedError) Is(target error) bool {
	_, ok := target.(*ServerClosedError)
	return ok
}
