local test = import 'jsonnet/test.libsonnet';
local model = test.model();

{
  model: model,
  name: 'test-evaluation-job-for-clear-parameter-mlflow-experiment',
  tags: ['benchmark-providers', 'ibm-clear', 'mlflow-parameter-experiment'],
  benchmarks: [
    test.benchmark('agentic-evaluation', 'ibm-clear', {
      agent_framework: 'langgraph',
      eval_model_name: model.name,
      inference_backend: 'litellm',
      mlflow_experiment_name: 'clear-parameter-fallback-fvt',
        mlflow_traces_experiment_name: test.env('CLEAR_TRACES_EXPERIMENT_NAME'),
        mlflow_traces_max_results: 1,
      observability_framework: 'mlflow',
      provider: 'openai',
      }),
  ],
}
