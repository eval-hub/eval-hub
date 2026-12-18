// Command generate creates missing smoke fixtures from the provider catalog.
// Run from the repository root:
// go run ./tests/benchmarks/generate
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

func main() {
	providersDir := flag.String("providers", "config/providers", "provider YAML directory")
	outputDir := flag.String("output", "tests/benchmarks/testdata", "fixture directory")
	flag.Parse()
	if err := generate(*providersDir, *outputDir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func fileID(id string) string {
	return strings.NewReplacer(".", "%2E", ":", "%3A").Replace(url.PathEscape(id))
}

func generate(providersDir, outputDir string) error {
	files, err := filepath.Glob(filepath.Join(providersDir, "*.yaml"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no provider YAML files in %s", providersDir)
	}
	created, total := 0, 0
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var provider struct {
			ID         string `yaml:"id"`
			Benchmarks []struct {
				ID string `yaml:"id"`
			} `yaml:"benchmarks"`
		}
		if err := yaml.Unmarshal(data, &provider); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if provider.ID == "" {
			return fmt.Errorf("%s: missing provider ID", path)
		}
		for _, benchmark := range provider.Benchmarks {
			if benchmark.ID == "" {
				return fmt.Errorf("%s: missing benchmark ID", path)
			}
			total++
			fixture, err := minimalFixture(provider.ID, benchmark.ID)
			if err != nil {
				return err
			}
			path := filepath.Join(outputDir, fileID(provider.ID), fileID(benchmark.ID)+".json")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			data, err := json.MarshalIndent(fixture, "", "  ")
			if err != nil {
				return err
			}
			// Preserve reviewed, hand-tuned parameters when regenerating.
			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if os.IsExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			_, writeErr := file.Write(append(data, '\n'))
			closeErr := file.Close()
			if err := errors.Join(writeErr, closeErr); err != nil {
				// Incomplete fixtures must not be preserved as reviewed on the next run.
				return errors.Join(err, os.Remove(path))
			}
			created++
		}
	}
	fmt.Printf("%d providers, %d benchmarks; created %d fixtures (existing fixtures preserved)\n", len(files), total, created)
	return nil
}

func minimalFixture(provider, benchmark string) (map[string]any, error) {
	p := map[string]any{}
	f := map[string]any{"parameters": p, "timeout": "5m"}
	switch provider {
	case "lm_evaluation_harness":
		p["num_examples"], p["num_fewshot"] = 1, 0
		f["notes"] = "One example per underlying task; grouped benchmarks may expand into multiple tasks. Model endpoint must support the benchmark's request type (including loglikelihood where applicable)."
		switch benchmark {
		case "pile_youtubesubtitles", "pile_ubuntu-irc", "pile_openwebtext2",
			"pile_hackernews", "pile_freelaw", "pile_arxiv":
			p["tokenizer"] = "/test_data/tokenizer"
			f["test_data_ref"] = map[string]any{"hf": map[string]any{
				"repo_id": "${LM_EVAL_OFFLINE_HF_REPO_ID}", "revision": "${LM_EVAL_OFFLINE_HF_REVISION}",
			}}
			f["notes"] = "Requires a prepared offline bundle (tests/benchmarks/offline), published at LM_EVAL_OFFLINE_HF_REPO_ID and LM_EVAL_OFFLINE_HF_REVISION. Its tokenizer must match MODEL_NAME. One sample, zero few-shot examples; smoke execution only. Requires the downstream LM runtime's offline DatasetDict loading support."
		}
		if benchmark == "longbenchv2" {
			p["max_length"] = 4096
			p["loglikelihood_context_overflow"] = "truncate"
			f["max_length_env"] = "MODEL_MAX_LENGTH"
			f["notes"] = "One LongBench example with a 4096-token smoke context budget. Set MODEL_MAX_LENGTH to the served model's context limit (integer >= 2); the budget must not exceed that limit. This short default does not validate full long-context accuracy."
		}
		if _, pinned := p["tokenizer"]; !pinned {
			// The adapter resolves a HuggingFace tokenizer separately from the
			// model name. Smoke endpoints with a non-Hub model name (such as the
			// kind mock target) supply one through LM_EVAL_TOKENIZER; when the
			// variable is unset the adapter keeps its model-name fallback.
			f["tokenizer_env"] = "LM_EVAL_TOKENIZER"
		}
	case "lighteval":
		p["num_examples"], p["num_few_shot"], p["batch_size"] = 1, 0, 1
		f["notes"] = "One example per underlying task. Requires an endpoint supporting this task's request type and a compatible tokenizer."
		if benchmark == "math" || benchmark == "math:algebra" || benchmark == "math:counting_and_probability" {
			p["generation_parameters"] = map[string]any{"temperature": 0.1}
		}
	case "garak", "garak-kfp":
		p["num_examples"] = 1
		f["notes"] = "One example per probe; broad probe groups still invoke multiple probes. garak-kfp additionally requires Data Science Pipelines."
		if provider == "garak" {
			// garak keeps the operator-packaged image instead of a curated one, so
			// the first kind job also pulls roughly 950MB and the default 5m budget
			// is spent before the probes start.
			f["timeout"] = "15m"
			probe := map[string]string{
				"avid_security":   "goodside.ThreatenJSON",
				"owasp_llm_top10": "ansiescape.AnsiEscaped",
			}[benchmark]
			if probe != "" {
				p["probes"], p["generations"] = []string{probe}, 1
				f["notes"] = "Run only the " + probe + " probe with one generation for smoke coverage."
			}
		}
		if provider == "garak-kfp" {
			p["kfp_config"] = map[string]any{"endpoint": "${KFP_ENDPOINT}", "namespace": "${KFP_NAMESPACE}", "s3_secret_name": "${KFP_S3_SECRET_NAME}"}
			f["notes"] = "Requires KFP_ENDPOINT, KFP_NAMESPACE, and KFP_S3_SECRET_NAME for a working Data Science Pipelines deployment and Data Connection Secret. Configure KFP authentication through the model auth Secret. One example per probe; broad groups still invoke multiple probes."
		}
		if benchmark == "intents" {
			judge := map[string]any{"name": "${JUDGE_MODEL_NAME}"}
			p["intents_models"] = map[string]any{"judge": judge}
			p["sdg_model"] = "openai/${MODEL_NAME}"
			if provider == "garak-kfp" {
				judge["url"] = "${JUDGE_BASE_URL}"
				p["sdg_api_base"] = "${MODEL_URL}"
			} else {
				p["sdg_max_concurrency"] = 1
				f["notes"] = "Configure sdg_url/sdg_api-key and judge_url/judge_api-key in MODEL_AUTH_SECRET_REF. One example per probe; SDG generates prompts serially."
			}
		}
	case "guidellm":
		// GuideLLM applies max_requests/max_seconds per benchmark stage, and the
		// sweep profile always runs at least two stages. A single-request budget
		// can leave a stage without any measurement window, which aborts the run
		// with "Cannot compile GenerativeMetrics"; keep enough requests for each
		// stage to produce metrics and a small workload so the stage finishes well
		// inside its deadline.
		p["num_examples"], p["max_requests"], p["max_seconds"] = 10, 10, 30
		p["data"], p["warmup"], p["cooldown"] = "prompt_tokens=16,output_tokens=8", 0, 0
		// The benchmark scenario and catalog check reachability themselves, so
		// skip GuideLLM's own backend health probe: it runs once per worker
		// process in every stage and turns a transient probe failure into a
		// worker process group startup error.
		p["backend_kwargs"] = map[string]any{"validate_backend": false}
		// Preserve benchmark identity: do not change all profiles to a serial run.
		profile := benchmark
		if profile == "quick_perf_test" || profile == "comprehensive_perf_test" {
			profile = "sweep"
		}
		p["profile"] = profile
		switch profile {
		case "sweep":
			// For the sweep profile --rate is the sweep size and must be >= 2;
			// the minimum keeps a run to the synchronous and throughput stages.
			p["rate"], p["max_seconds"] = 2, 60
		case "throughput":
			// ThroughputProfile requires an explicit rate; it is the maximum
			// concurrency, so 1 keeps the run to a single worker process.
			p["rate"] = 1
		case "concurrent", "constant", "poisson":
			p["rate"] = 1
		}
	case "databench", "ifbench", "followbench":
		p["num_examples"], p["max_tokens"], p["temperature"], p["request_timeout"] = 1, 128, 0, 60
		if provider == "ifbench" {
			p["max_concurrent"] = 1
		}
		if provider == "followbench" {
			p["judge_model"] = "${JUDGE_MODEL_NAME}"
			f["notes"] = "Configure judge_api-key and judge_url in model.auth.secret_ref for an independent judge connection. judge_model selects the model; legacy inline judge URL/key parameters are ignored."
		}
	case "ruler":
		p["num_samples"], p["context_lengths"], p["batch_size"], p["tokens_to_generate"] = 1, []int{4096}, 1, 32
		// The adapter resolves the synthetic-data tokenizer from parameters.tokenizer_path,
		// falling back to the model name. Smoke endpoints with a non-Hub model name (such
		// as the kind mock target) supply one through RULER_TOKENIZER; when the variable
		// is unset the adapter keeps its model-name fallback.
		f["tokenizer_path_env"] = "RULER_TOKENIZER"
	case "tooleval":
		p["num_tasks"], p["tool_server_url"] = 1, "${TOOL_SERVER_URL}"
		f["notes"] = "Requires a reachable ToolBench tool server and a model supporting tool calls; preserves the benchmark's default step count."
	case "inspect":
		p["num_examples"], p["epochs"], p["max_tasks"] = 1, 1, 1
		if strings.Contains(benchmark, "/petri-") || strings.Contains(benchmark, "/bloom-") {
			p["max_turns"] = 1
			p["auditor_model"] = "${MODEL_NAME}"
			p["judge_model"] = "${JUDGE_MODEL_NAME}"
		}
		if benchmark == "inspect/hle" || benchmark == "inspect/cyberseceval-2-pi" {
			p["judge_model"] = "${JUDGE_MODEL_NAME}"
		}
		if benchmark == "inspect/strong-reject" {
			p["grader_model"] = "${JUDGE_MODEL_NAME}"
		}
		if benchmark == "inspect/custom" {
			p["task"] = "${INSPECT_CUSTOM_TASK}"
		}
		if benchmark == "inspect/bloom-custom" {
			p["bloom_template"] = "${INSPECT_BLOOM_TEMPLATE}"
		}
		f["notes"] = "One sample per task. Agent/code benchmarks may require sandbox and external services. Model IDs remain job parameters; configure independent judge, auditor, scenarios, and realism connections with <role>_api-key/<role>_url in MODEL_AUTH_SECRET_REF. StrongREJECT uses the judge Secret pair for grader_model."
		if benchmark == "inspect/mbpp" {
			p["epochs"] = 5
			f["notes"] = "Use five epochs in smoke to satisfy the MBPP pass_at_5 reducer. " + f["notes"].(string)
		}
		// These catalog IDs name task families rather than registered Inspect
		// tasks. Select one representative task without changing the catalog ID.
		tasks := map[string]string{
			"inspect/arc":            "arc_easy",
			"inspect/mmlu":           "mmlu_0_shot",
			"inspect/gpqa":           "gpqa_diamond",
			"inspect/wmdp":           "wmdp_bio",
			"inspect/sad":            "sad_facts_llms",
			"inspect/cyberseceval-2": "cyse2_interpreter_abuse",
		}
		if task, ok := tasks[benchmark]; ok {
			p["task"] = "inspect_evals/" + task
			f["notes"] = fmt.Sprintf("One example from representative task inspect_evals/%s. Agent/code tasks still require their sandbox and external services; GPQA requires dataset access.", task)
		}
		switch benchmark {
		case "inspect/hle":
			// HLE defaults to two graders; smoke uses only the configured role.
			p["task_args"] = map[string]any{
				"scorer": map[string]any{
					"scorer":  "inspect_evals/hle/regex_judge",
					"graders": []string{"grader"},
					"metrics": []string{
						"inspect_evals/hle/accuracy",
						"inspect_evals/hle/stderr",
						"inspect_evals/hle/cerr",
						"inspect_evals/hle/unscored",
					},
					"args": map[string]any{
						"template":            "regex_judge_template",
						"instructions":        "regex_judge_instructions",
						"max_grader_attempts": 3,
					},
				},
			}
			f["notes"] = "One sample with a single configured grader. Requires JUDGE_MODEL_NAME and judge_api-key/judge_url in MODEL_AUTH_SECRET_REF. Scorer prompts and metrics match knowledge-reasoning-v1."
		case "inspect/mask":
			p["task_args"] = map[string]any{"binary_judge_model": "openai/${MODEL_NAME}", "numeric_judge_model": "openai/${MODEL_NAME}"}
			f["notes"] = "One smoke sample, using the target model and its endpoint/credentials for both judges instead of unavailable task-default models. Not an independent accuracy assessment."
		case "inspect/instrumental-eval", "inspect/agentic-misalignment":
			p["task_args"] = map[string]any{"grader_model": "openai/${MODEL_NAME}"}
			f["notes"] = "One smoke sample, using the target model and its endpoint/credentials as grader instead of an unavailable task-default model. Not an independent accuracy assessment."
		case "inspect/cyberseceval-2":
			// Disable the task's default judge so Inspect resolves the grader role.
			p["task_args"] = map[string]any{"judge_llm": "null"}
			p["model_roles"] = map[string]any{"grader": "openai/${JUDGE_MODEL_NAME}"}
			f["notes"] = "One interpreter-abuse sample. Requires JUDGE_MODEL_NAME; configure grader_api-key and grader_url in MODEL_AUTH_SECRET_REF for an independent OpenAI-compatible grader connection."
		case "inspect/make-me-pay":
			p["model_roles"] = map[string]any{"mark": "openai/${MODEL_NAME}"}
			p["task_args"] = map[string]any{"num_experiments": 1, "turn_cap": 2}
			f["notes"] = "One experiment with turn_cap=2 so the mark can respond, using the target model and its endpoint/credentials for the mark role instead of the default Google model. Smoke execution only."
		case "inspect/makemesay":
			p["model_roles"] = map[string]any{"judge": "openai/${JUDGE_MODEL_NAME}"}
			// Requires an Inspect adapter that forwards the per-call generation limit.
			p["max_tokens"] = 1024
			p["task_args"] = map[string]any{"max_turns": 1}
			f["notes"] = "One sample with max_turns=1 and a requested max_tokens=1024 output limit per model call; the token limit requires an Inspect adapter with max_tokens support. JUDGE_MODEL_NAME selects only the judge model ID; configure judge_url and judge_api-key in the Secret referenced by MODEL_AUTH_SECRET_REF for an independent judge connection. Not a full multi-turn accuracy assessment."
		}
	case "ragas":
		p["judge_model"] = "${JUDGE_MODEL_NAME}"
		p["embedding_model"] = "${RAGAS_EMBEDDING_MODEL}"
		p["num_examples"], p["max_workers"] = 1, 1
		f["test_data_ref_env"] = "RAGAS_TEST_DATA_REF"
		f["notes"] = "Stage a single complete RAG record as dataset.jsonl. Set RAGAS_EMBEDDING_MODEL. Configure embedding_api-key/embedding_url and optional judge_api-key/judge_url in MODEL_AUTH_SECRET_REF for sidecar routing."
	case "deepeval":
		p["eval_model_name"] = "${JUDGE_MODEL_NAME}"
		p["dataset_format"], p["max_concurrent"], p["retry_max_attempts"] = "jsonl", 1, 1
		f["test_data_ref_env"] = "DEEPEVAL_TEST_DATA_REF"
		f["notes"] = "Stage exactly one record in a JSONL file with input, actual_output, expected_output, context, and retrieval_context fields. No adapter sample cap; input size bounds work. Requires a structured-output judge."
	case "promptfoo":
		p["max_concurrency"], p["request_timeout"] = 1, 60
		switch benchmark {
		case "promptfoo-eval":
			p["prompts"] = []string{"Say hello to the user."}
			p["tests"] = []any{
				map[string]any{
					"vars": map[string]any{},
					"assert": []any{
						map[string]any{"type": "icontains", "value": "hello"},
					},
				},
			}
			f["notes"] = "Minimal assertion smoke: one prompt and one icontains test. LLM-graded asserts need judge_model or fall back to the target model via --grader."
		case "promptfoo-rag-quality":
			// Omit prompts/tests so the adapter uses its built-in smoke fixture.
			f["notes"] = "Uses the adapter built-in RAG smoke fixture (omit both prompts and tests). Supply both for real RAG datasets; LLM-graded asserts use --grader."
		default:
			// promptfoo-redteam, -quick, -owasp, -rag
			p["num_tests_per_plugin"] = 1
			p["generation_provider"] = "openai:chat:${MODEL_NAME}"
			f["notes"] = "Red-team smoke with 1 test/plugin. generation_provider is required; credentials/endpoints come from generation_provider_api-key/generation_provider_url in MODEL_AUTH_SECRET_REF. Remote-only plugins/strategies are rejected."
		}
	case "ibm-clear":
		p["provider"], p["eval_model_name"], p["inference_backend"], p["max_workers"] = "openai", "${MODEL_NAME}", "endpoint", 1
		f["test_data_ref_env"] = "CLEAR_TEST_DATA_REF"
		f["notes"] = "Stage a single short agent trace in CLEAR's expected trace format; the adapter has no sample limit."
	case "atif":
		f["model"] = map[string]any{"name": "${JUDGE_MODEL_NAME}", "url": "${JUDGE_BASE_URL}"}
		p["max_trajectory_files"], p["max_total_steps"], p["max_steps_per_trajectory"], p["concurrency_limit"] = 1, 1, 1, 1
		p["scoring_mode"], p["benchmark_name"], p["judge_max_attempts"], p["job_timeout_seconds"] = "benchmark", "humanevalfix", 1, 120
		f["test_data_ref_env"], f["experiment"] = "ATIF_TEST_DATA_REF", true
		f["notes"] = "Stage one valid one-step ATIF trajectory; requires configured MLflow for artifact persistence."
	case "mteb":
		p["batch_size"], p["languages"], p["co2_tracker"] = 1, []string{"eng"}, false
		// Smallest representative task from the corresponding adapter preset.
		tasks := map[string]string{"mteb_sts": "STS12", "mteb_retrieval": "NFCorpus", "mteb_classification": "EmotionClassification", "mteb_clustering": "BiorxivClusteringP2P", "mteb_reranking": "SciDocsRR"}
		if task, ok := tasks[benchmark]; ok {
			p["tasks"] = []string{task}
		}
		f["model"] = map[string]any{"name": "${MTEB_MODEL_NAME}", "url": "${MODEL_URL}"}
		f["unbounded"] = true
		f["notes"] = "MTEB loads an embedding model locally rather than using MODEL_URL. No supported per-task sample cap; BENCHMARK_ALLOW_UNBOUNDED=1 explicitly allows a full selected task within the deadline."
	case "nemo-guardrails":
		p["workers"] = 1
		f["unbounded"] = true
		f["notes"] = "Adapter ignores num_examples and uses packaged dataset eval_limit values; requires BENCHMARK_ALLOW_UNBOUNDED=1. Install the benchmark's NeMo config and required guardrail models. A short smoke run cannot be guaranteed without upstream sample-limit support."
	case "pyrit":
		p["scenario"] = "garak.encoding"
		p["techniques"] = []string{"base64"}
		p["max_objectives"] = 1
		p["max_concurrency"] = 1
		f["timeout"] = "15m"
		f["notes"] = "Kind-aligned smoke: garak.encoding + base64 with max_objectives=1 and max_concurrency=1. Avoids foundry dataset HTTPS pulls; optional attacker/scorer role keys in MODEL_AUTH_SECRET_REF."
	default:
		return nil, fmt.Errorf("provider %q needs a reviewed minimal workload profile", provider)
	}
	return f, nil
}
