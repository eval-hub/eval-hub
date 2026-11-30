package handlers

import (
	"github.com/eval-hub/eval-hub/internal/eval_hub/abstractions"
	"github.com/eval-hub/eval-hub/internal/eval_hub/config"
	"github.com/eval-hub/eval-hub/internal/eval_hub/evalcards"
	generationservice "github.com/eval-hub/eval-hub/internal/eval_hub/generation/service"
	"github.com/eval-hub/eval-hub/internal/eval_hub/mlflow"
	"github.com/eval-hub/eval-hub/internal/eval_hub/oci"
	"github.com/eval-hub/eval-hub/pkg/mlflowclient"
	"github.com/go-playground/validator/v10"
)

// Contains the service state information that handlers can access
type Handlers struct {
	storage                abstractions.Storage
	validate               *validator.Validate
	runtime                abstractions.Runtime
	mlflowClient           *mlflowclient.Client
	mlflowWorkspaceSupport *mlflow.WorkspaceSupport
	resultsExporter        evalcards.ResultsExporter
	bundlePublisherFactory oci.BundlePublisherFactory
	serviceConfig          *config.Config
	generation             *generationservice.Service
	guardrailsReady        func() bool
}

// ConfigureCollectionGeneration binds the generation lifecycle and deployment readiness.
func (h *Handlers) ConfigureCollectionGeneration(service *generationservice.Service, guardrailsReady func() bool) {
	h.generation = service
	h.guardrailsReady = guardrailsReady
}

// New wires handler dependencies; callers configure the services used by their routes.
func New(
	storage abstractions.Storage,
	validate *validator.Validate,
	runtime abstractions.Runtime,
	mlflowClient *mlflowclient.Client,
	mlflowWorkspaceSupport *mlflow.WorkspaceSupport,
	serviceConfig *config.Config,
	resultsExporter evalcards.ResultsExporter,
	bundlePublisherFactory oci.BundlePublisherFactory,
) *Handlers {
	return &Handlers{
		storage:                storage,
		validate:               validate,
		runtime:                runtime,
		mlflowClient:           mlflowClient,
		mlflowWorkspaceSupport: mlflowWorkspaceSupport,
		resultsExporter:        resultsExporter,
		bundlePublisherFactory: bundlePublisherFactory,
		serviceConfig:          serviceConfig,
	}
}
