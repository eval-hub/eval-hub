"""Regression tests for the development-only collection generation profile."""

import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
import unittest


LIBRARY = Path(__file__).parent.resolve() / "lib/dev-generation.sh"


class GenerationProfileTest(unittest.TestCase):
    def run_shell(self, body, **overrides):
        with TemporaryDirectory() as work_dir:
            work = Path(work_dir)
            (work / "policy.yaml").touch()
            overlay = work / "overlays" / "kind"
            overlay.mkdir(parents=True)
            (overlay / "kustomization.yaml").write_text("components:\n  - ../../components/webhook\npatches:\n")
            env = dict(
                os.environ,
                AIRGAP="false",
                GENERATION_GUARDRAILS="",
                GENERATION_GUARDRAILS_POLICY=str(work / "policy.yaml"),
                GENERATION_MODEL_URL="",
                GENERATION_MODEL_SECRET_REF="",
                GENERATION_POLICY_NAME="",
                GENERATION_POLICY_IMAGE="",
                KUBECONFIG_FILE="kind-dev.yaml",
                PROFILE_OVERLAY=str(overlay),
            )
            env.update(overrides)
            result = subprocess.run(
                ["bash", "-euo", "pipefail", "-c",
                 """
                 fail() { printf '%s\\n' "$1" >&2; exit 1; }
                 kubectl() { return 0; }
                 need_command() { command -v "$1" >/dev/null; }
                 check_resource_ownership() { :; }
                 source "$1"
                 """ + body, "bash", str(LIBRARY)],
                env=env, text=True, capture_output=True, check=False,
            )
            patch = overlay / "generation-patch.json"
            return result, json.loads(patch.read_text()) if patch.exists() else None

    def test_disabled_renders_no_development_overrides(self):
        result, patch = self.run_shell('validate_generation_inputs; render_generation_overlay "$PROFILE_OVERLAY"')
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertIsNone(patch)

    def test_bypass_is_explicit_and_does_not_start_nemo(self):
        result, patch = self.run_shell(
            'validate_generation_inputs; render_generation_overlay "$PROFILE_OVERLAY"',
            GENERATION_GUARDRAILS="off",
        )
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertEqual(
            {"EVALHUB_DEV_DEPLOYMENT": "true", "EVALHUB_GENERATION_GUARDRAILS_MODE": "dev_bypass"},
            {entry["value"]["name"]: entry["value"]["value"] for entry in patch},
        )

    def test_required_mode_reuses_nemo_controller_and_policy(self):
        result, patch = self.run_shell(
            'validate_generation_inputs; render_generation_overlay "$PROFILE_OVERLAY"',
            GENERATION_GUARDRAILS="on", GENERATION_POLICY_NAME="policy-v1",
        )
        self.assertEqual(0, result.returncode, result.stderr)
        self.assertIn("--enable-services=NEMO_GUARDRAILS", [entry["value"] for entry in patch])
        self.assertEqual(
            {"EVALHUB_DEV_DEPLOYMENT": "false", "EVALHUB_GENERATION_GUARDRAILS_MODE": "required",
             "EVALHUB_GENERATION_GUARDRAILS_POLICY_CONFIGMAP": "policy-v1"},
            {entry["value"]["name"]: entry["value"]["value"] for entry in patch if "/env/" in entry["path"]},
        )

    def test_rejects_invalid_options_before_deployment(self):
        for overrides, message in [
            ({"GENERATION_GUARDRAILS": "maybe"}, "must be off or on"),
            ({"GENERATION_GUARDRAILS": "on", "GENERATION_GUARDRAILS_POLICY": ""}, "approved NeMo policy"),
            ({"GENERATION_GUARDRAILS": "off", "AIRGAP": "true"}, "needs AIRGAP=false"),
            ({"GENERATION_GUARDRAILS": "off", "GENERATION_MODEL_URL": "https://model.example/v1?api_key=value"},
             "without credentials, query or fragment"),
        ]:
            with self.subTest(message=message):
                result, _ = self.run_shell("validate_generation_inputs", **overrides)
                self.assertEqual(1, result.returncode)
                self.assertIn(message, result.stderr)
