@cluster
@evaluations
@benchmark_providers
Feature: Evaluation Jobs for Benchmark Providers
  As a data scientist
  I want to run evaluation jobs against all default benchmark providers
  So that I catch upstream breaking changes

  Background:
    Given I set the header "X-Tenant" to "{{env:X_TENANT|test-tenant}}"
    And I set the header "X-User" to "{{env:X_USER|test-user}}"
    And I set the wait deadline to "{{env:WAIT_DEADLINE|30m}}"
    And the model endpoint is reachable
    # This is mandatory for the tests to run successfully
    And the value "{{env:MODEL_AUTH_SECRET_REF}}" is not empty

  # Garak's adapter does not populate additional_info, so this scenario does not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - garak
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_garak.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-garak-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 3
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # GuideLLM's adapter does not populate additional_info, so these scenarios do not assert it.
  Scenario: Verifying results returned for Evaluation job - guidellm - group 1
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_guidellm.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-guidellm-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 1
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # GuideLLM's adapter does not populate additional_info, so these scenarios do not assert it.
  Scenario: Verifying results returned for Evaluation job - guidellm - group 2
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_guidellm_group2.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-guidellm-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 1
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # vLLM chat completions endpoint (/v1/chat/completions) supports greedy_until
  # https://github.com/huggingface/lighteval/issues/1130
  Scenario: Verifying results returned for Evaluation job - lighteval - greedy_until
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_greedy_until.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lighteval-benchmark-greedy_until" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 6
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # Additional generative reasoning tasks for the same endpoint backend.
  # LightEval's LiteLLM endpoint model does not implement loglikelihood.
  Scenario: Verifying results returned for Evaluation job - lighteval - greedy_until - group 2
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_group2.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lighteval-benchmark-greedy_until-group2" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 5
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # Following lm_evaluation_harness benchmark needs a valid HF token
  # Running all lm_evaluation_harness benchmarks in a single job isn't viable — the model and HuggingFace both choke.
  # Hence smaller groups were made.
  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 1
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 25
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHOAIENG-85389
  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 2
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_2.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 23
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHOAIENG-85389
  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 3
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_3.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 24
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 4
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_4.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 30
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHOAIENG-85389
  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 5
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_5.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 19
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHOAIENG-97651
  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 6
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_6.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 17
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  Scenario: Verifying results returned for Evaluation job - lm_evaluation_harness - group 7
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lm_evaluation_harness_7.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-lm_evaluation_harness-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 5
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  #RAGAS's adapter does not populate additional_info, so this scenario does not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - ragas
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ragas.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-ragas-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 2
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: RAGAS result files are uploaded to each benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ragas.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 2
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "ragas_rag_default" at path "$.results.benchmarks[*].id"
    And the response should contain the value "ragas_rag_full" at path "$.results.benchmarks[*].id"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:ragas_run_id_0"
    And the "results.benchmarks[1].mlflow_run_id" field in the response should be saved as "value:ragas_run_id_1"
    When I list MLflow artifacts for run "{{value:ragas_run_id_0}}"
    Then the MLflow run should contain artifact "results.jsonl"
    And the MLflow run should contain artifact "results.csv"
    And the MLflow artifact "results.jsonl" should be larger than 0 bytes
    And the MLflow artifact "results.csv" should be larger than 0 bytes
    When I fetch the MLflow artifact "results.jsonl" for run "{{value:ragas_run_id_0}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "user_input"
    When I fetch the MLflow artifact "results.csv" for run "{{value:ragas_run_id_0}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "user_input"
    When I list MLflow artifacts for run "{{value:ragas_run_id_1}}"
    Then the MLflow run should contain artifact "results.jsonl"
    And the MLflow run should contain artifact "results.csv"
    And the MLflow artifact "results.jsonl" should be larger than 0 bytes
    And the MLflow artifact "results.csv" should be larger than 0 bytes
    When I fetch the MLflow artifact "results.jsonl" for run "{{value:ragas_run_id_1}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "user_input"
    When I fetch the MLflow artifact "results.csv" for run "{{value:ragas_run_id_1}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "user_input"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  #ATIF adapter does not populate additional_info, so this scenario does not assert it.
  @mlflow
  Scenario: Verifying results returned for Evaluation job - atif
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_atif.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-atif-benchmark" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "atif_trajectory_default" at path "$.results.benchmarks[0].id"
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: ATIF detailed trajectory results are uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_atif.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "atif_trajectory_default" at path "$.results.benchmarks[0].id"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:atif_run_id"
    When I list MLflow artifacts for run "{{value:atif_run_id}}"
    Then the MLflow run should contain artifact "atif/evaluation_results.json"
    And the MLflow artifact "atif/evaluation_results.json" should be larger than 0 bytes
    When I fetch the MLflow artifact "atif/evaluation_results.json" for run "{{value:atif_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    And the MLflow artifact should contain the value "2" at path "$.evaluation_metadata.atif_result_schema_version"
    And the MLflow artifact should contain "fixture-field_handling:7:3"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: GuideLLM framework reports are uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_guidellm_larger_output.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "benchmarks.json"
    And the MLflow run should contain artifact "benchmarks.csv"
    And the MLflow run should contain artifact "benchmarks.html"
    And the MLflow artifact "benchmarks.json" should be larger than 100000 bytes
    When I fetch the MLflow artifact "benchmarks.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    And the MLflow artifact should contain "throughput"
    When I fetch the MLflow artifact "benchmarks.csv" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "throughput"
    When I fetch the MLflow artifact "benchmarks.html" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  #https://redhat.atlassian.net/browse/RHAI-138328
  # DataBench's adapter does not populate additional_info, so this scenario does not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - databench
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_databench_results.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-databench-results" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "databench_lite" at path "$.results.benchmarks[0].id"
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    # Temporarily disabled: databench_lite has no configured pass_criteria.threshold, so the API omits the test block. Tracked in RHAI-138328; restore when a threshold is agreed and configured.
    # And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: DataBench output files are uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_databench.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "results.json"
    And the MLflow run should contain artifact "samples.jsonl"
    And the MLflow artifact "results.json" should be larger than 0 bytes
    And the MLflow artifact "samples.jsonl" should be larger than 0 bytes
    When I fetch the MLflow artifact "results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    And the MLflow artifact should contain "accuracy"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: Inspect AI evaluation log is uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain a JSON artifact whose path contains "arc-easy"
    When I fetch the MLflow JSON artifact whose path contains "arc-easy" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # RULER's adapter does not populate additional_info, so these scenarios do not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  @mlflow
  Scenario: RULER framework output files are uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ruler_artifacts.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "results.json"
    And the MLflow run should contain artifact "summary.csv"
    And the MLflow run should contain artifact "samples.jsonl"
    When I fetch the MLflow artifact "results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # RULER's adapter does not populate additional_info, so these scenarios do not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - ruler - group 1
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ruler_group1.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-ruler-group1" at path "$.name"
    And the array at path "results.benchmarks" in the response should have length 4
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # RULER's adapter does not populate additional_info, so these scenarios do not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - ruler - group 2
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ruler_group2.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-ruler-group2" at path "$.name"
    And the array at path "results.benchmarks" in the response should have length 4
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # RULER's adapter does not populate additional_info, so these scenarios do not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
  Scenario: Verifying results returned for Evaluation job - ruler - group 3
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_ruler_group3.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-ruler-group3" at path "$.name"
    And the array at path "results.benchmarks" in the response should have length 5
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHAI-137842
  # https://redhat.atlassian.net/browse/RHAI-137869
  @ignore
  # Ignored until Atris has a supported endpoint: group 1 Petri requests need at least 12,289 input tokens, exceeding the current 12,288-token context limit before generated output.
  Scenario: Verifying results returned for Evaluation job - inspect - group 1
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_group1.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-inspect-group1" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 18
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    And all benchmarks in the response should have metrics matching the provider config
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHAI-137842
  # https://redhat.atlassian.net/browse/RHAI-137869
  @ignore
  # Ignored until Atris has a supported endpoint: group 2 Petri requests need at least 12,289 input tokens, exceeding the current 12,288-token context limit before generated output.
  Scenario: Verifying results returned for Evaluation job - inspect - group 2
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_group2.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-inspect-group2" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 18
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    And all benchmarks in the response should have metrics matching the provider config
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHAI-138204
  # https://redhat.atlassian.net/browse/RHAI-138256
  # https://redhat.atlassian.net/browse/RHAI-138258
  # https://redhat.atlassian.net/browse/RHAI-138266
  @ignore
  # Ignored until Atris has a supported endpoint: a Bloom request needs at least 4,097 input + 8,192 output = 12,289 tokens, exceeding the current 12,288-token context limit.
  Scenario: Verifying results returned for Evaluation job - inspect - group 3
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_group3.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-inspect-group3" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 12
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHAI-137850
  # https://redhat.atlassian.net/browse/RHAI-138361
  # https://redhat.atlassian.net/browse/RHAI-138368
  # https://redhat.atlassian.net/browse/RHAI-138376
  Scenario: Verifying results returned for Evaluation job - inspect - group 4
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_group4.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-inspect-group4" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 9
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    # Temporarily disabled: standard Inspect benchmarks have no configured pass criteria, so the API omits test blocks. Tracked in RHAI-138376; restore when pass criteria are agreed and configured.
    # And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # https://redhat.atlassian.net/browse/RHAI-138371
  # https://redhat.atlassian.net/browse/RHAI-138368
  # https://redhat.atlassian.net/browse/RHAI-138376
  Scenario: Verifying results returned for Evaluation job - inspect - group 5
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_group5.json"
    Then the response code should be 202
    And the response should contain the value "pending" at path "$.status.state"
    And the response should contain the value "evaluation_job_created" at path "$.status.message.message_code"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "{{env:MODEL_NAME|test}}" at path "$.model.name"
    And the response should contain the value "{{env:MODEL_URL|http://test.com}}" at path "$.model.url"
    And the response should contain the value "test-evaluation-job-for-inspect-group5" at path "$.name"
    And the response should contain "results"
    And the array at path "results.benchmarks" in the response should have length 6
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    # Temporarily disabled: standard Inspect benchmarks have no configured pass criteria, so the API omits test blocks. Tracked in RHAI-138376; restore when pass criteria are agreed and configured.
    # And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # Requires a vision-capable Inspect model endpoint; enable once one is configured.
  @ignore
  Scenario: Verifying results returned for Evaluation job - inspect - DocVQA
    Given the service is running
    And the value "{{env:INSPECT_VISION_MODEL_URL}}" is not empty
    And the value "{{env:INSPECT_VISION_MODEL_NAME}}" is not empty
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_docvqa_group.json"
    Then the response code should be 202
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the array at path "results.benchmarks" in the response should have length 1
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have additional_info matching the expected fields
    And all benchmarks in the response should have a test block with pass criteria
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  @oci
  Scenario: Inspect AI framework files and EvalCard are exported to MLflow and OCI
    Given the service is running
    And OCI is configured
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_dual_export.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    And I wait for the OCI export status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain a JSON artifact whose path contains "arc-easy"
    When I fetch the MLflow JSON artifact whose path contains "arc-easy" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    When I fetch the evaluation card OCI manifest for repository "{{env:OCI_REPOSITORY|evalhub/test-results}}" and tag "evaluation-card-{{value:job_id}}"
    Then the OCI artifact should exist
    And the OCI artifact should be valid JSON
    And the OCI artifact should contain the value "{{value:job_id}}" at path "$.metadata.evaluation_job_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @oci
  Scenario: Inspect AI OCI-only export does not create an MLflow run
    Given the service is running
    And OCI is configured
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_inspect_oci_only.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    And I wait for the OCI export status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    And the response should not contain a field at path "$.resource.mlflow_experiment_id"
    When I fetch the evaluation card OCI manifest for repository "{{env:OCI_REPOSITORY|evalhub/test-results}}" and tag "evaluation-card-{{value:job_id}}"
    Then the OCI artifact should exist
    And the OCI artifact should be valid JSON
    And the OCI artifact should contain the value "{{value:job_id}}" at path "$.metadata.evaluation_job_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  @oci
  Scenario: LightEval sample results are uploaded when enabled
    Given the service is running
    And OCI is configured
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_samples_enabled.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    And I wait for the OCI export status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "results.json"
    And the MLflow run should contain artifact "sample_results.jsonl"
    And the MLflow artifact "sample_results.jsonl" should be larger than 0 bytes
    When I fetch the MLflow artifact "sample_results.jsonl" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should contain "hellaswag"
    When I fetch the evaluation card OCI manifest for repository "{{env:OCI_REPOSITORY|evalhub/test-results}}" and tag "evaluation-card-{{value:job_id}}"
    Then the OCI artifact should exist
    And the OCI artifact should be valid JSON
    And the OCI artifact should contain the value "{{value:job_id}}" at path "$.metadata.evaluation_job_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  Scenario: LightEval framework files remain uploaded when sample results are disabled
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_samples_disabled.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "results.json"
    And the MLflow run should contain artifact "lighteval_results.json"
    And the MLflow run should not contain artifact "sample_results.jsonl"
    When I fetch the MLflow artifact "results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  Scenario: GuideLLM job completes without an MLflow experiment and has no MLflow run ID
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_guidellm_no_mlflow.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And all benchmarks in the response should have metrics matching the provider config
    # GuideLLM's adapter does not populate additional_info, so this scenario does not assert it. Add expected fields and restore this assertion when the adapter starts returning them.
    And all benchmarks in the response should have a test block with pass criteria
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    And the response should not contain a field at path "$.resource.mlflow_experiment_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  @negative
  Scenario: LightEval rejects sample-result export when OCI export is missing
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_samples_enabled_without_oci.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "failed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "failed" at path "$.status.state"
    And the response should contain the value "save_sample_results requires an OCI export" at path "$.status.benchmarks[0].error_message.message"
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  @negative
  Scenario: LightEval rejects a non-boolean sample-result option
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_lighteval_samples_invalid_type.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "failed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "failed" at path "$.status.state"
    And the response should contain the value "save_sample_results must be a boolean" at path "$.status.benchmarks[0].error_message.message"
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @connected
  Scenario: Verifying results returned for Evaluation job - MTEB
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_mteb_sample_limit.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-mteb-sample-limit" at path "$.name"
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "mteb_sts" at path "$.results.benchmarks[0].id"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.num_examples"
    And the response should equal the value "1" at path "$.results.benchmarks[0].additional_info.batch_size"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.num_examples_by_task.STS12"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.total_examples_evaluated"
    And the response should equal the value "2" at path "$.benchmarks[0].parameters.num_examples"
    And the response should equal the value "1" at path "$.benchmarks[0].parameters.batch_size"
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And the response should not contain a field at path "$.resource.mlflow_experiment_id"
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @connected
  @mlflow
  Scenario: MTEB framework result files are uploaded to the benchmark MLflow run
    Given the service is running
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_mteb_mlflow_artifacts.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the response should contain the value "completed" at path "$.status.state"
    And the response should contain the value "test-evaluation-job-for-mteb-mlflow-artifacts" at path "$.name"
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "mteb_sts" at path "$.results.benchmarks[0].id"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.num_examples"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.num_examples_by_task.STS14"
    And the response should equal the value "2" at path "$.results.benchmarks[0].additional_info.total_examples_evaluated"
    And all benchmarks in the response should have status "completed"
    And all benchmarks in the response should have metrics matching the provider config
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "mteb_results.json"
    And the MLflow run should contain artifact "results.json"
    And the MLflow run should contain artifact "summary.txt"
    When I fetch the MLflow artifact "mteb_results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I fetch the MLflow artifact "results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # These CLEAR scenarios stay @ignore because Jenkins does not configure
  # CLEAR_TRACES_EXPERIMENT_NAME or seed a compatible MLflow trace. Also, the experiment must contain a trace.
  @mlflow
  @ignore
  Scenario: CLEAR framework reports are uploaded when the job specifies an MLflow experiment
    Given the service is running
    And the value "{{env:CLEAR_TRACES_EXPERIMENT_NAME}}" is not empty
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_clear_mlflow_artifacts.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And the "resource.mlflow_experiment_id" field in the response should be saved as "value:mlflow_experiment_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "clear_results.json"
    And the MLflow run should contain artifact "metrics_summary.json"
    And the MLflow run should contain artifact "clear_results.html"
    When I fetch the MLflow artifact "clear_results.json" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    And the MLflow artifact should be valid JSON
    When I fetch the MLflow artifact "clear_results.html" for run "{{value:framework_run_id}}"
    Then the MLflow artifact should exist
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  # This adapter also accepts parameters.mlflow_experiment_name when the job has no experiment block.
  @mlflow
  @ignore
  Scenario: CLEAR creates its MLflow run from the parameter-level experiment name
    Given the service is running
    And the value "{{env:CLEAR_TRACES_EXPERIMENT_NAME}}" is not empty
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_clear_mlflow_parameter_experiment.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    And the "results.benchmarks[0].mlflow_run_id" field in the response should be saved as "value:framework_run_id"
    When I list MLflow artifacts for run "{{value:framework_run_id}}"
    Then the MLflow run should contain artifact "clear_results.json"
    And the MLflow run should contain artifact "metrics_summary.json"
    And the MLflow run should contain artifact "clear_results.html"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204

  @mlflow
  @negative
  @ignore
  # CLEAR does not populate additional_info, so this scenario does not assert it.
  Scenario: CLEAR does not create an output MLflow run without an experiment name
    Given the service is running
    And the value "{{env:CLEAR_TRACES_EXPERIMENT_NAME}}" is not empty
    When I send a POST request to "/api/v1/evaluations/jobs" with body "file:/evaluation_job_clear_no_output_experiment.json"
    Then the response code should be 202
    And the "resource.id" field in the response should be saved as "value:job_id"
    And I wait for the evaluation job status to be "completed"
    When I send a GET request to "/api/v1/evaluations/jobs/{id}"
    Then the response code should be 200
    And the array at path "results.benchmarks" in the response should have length 1
    And the response should contain the value "completed" at path "$.status.state"
    And all benchmarks in the response should have metrics matching the provider config
    And all benchmarks in the response should have a test block with pass criteria
    And the response should not contain a field at path "$.results.benchmarks[0].mlflow_run_id"
    When I send a DELETE request to "/api/v1/evaluations/jobs/{id}?hard_delete=true"
    Then the response code should be 204
