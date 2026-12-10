"""Populate and verify the model caches from inside the Kind NeMo pod."""

import json
import os
from pathlib import Path
from urllib.request import Request, urlopen


def check(role, text, expected_rails):
    request = Request(
        "http://127.0.0.1:8000/v1/guardrail/checks",
        data=json.dumps(
            {"model": "evalhub-collection-generation", "messages": [{"role": role, "content": text}]}
        ).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urlopen(request, timeout=300) as response:
        result = json.load(response)
    messages = result.get("messages") or []
    expected = dict.fromkeys(expected_rails, {"status": "success"})
    if result["status"] != "success" or len(messages) != 1 or messages[0].get("rails") != expected:
        raise SystemExit(f"NeMo {role} detector warm-up failed. Inspect the NeMo pod logs.")


if __name__ == "__main__":
    import certifi

    # The proxy uses a Kind serving CA bundle. Use public trust roots for
    # this separate download process.
    os.environ["SSL_CERT_FILE"] = certifi.where()
    os.environ["REQUESTS_CA_BUNDLE"] = certifi.where()
    os.environ["HF_HUB_DISABLE_XET"] = "1"
    from huggingface_hub import snapshot_download

    config = json.loads(Path("/app/config/evalhub-generation/config.yaml").read_text(encoding="utf-8"))
    for classifier in config["rails"]["config"]["hf_classifier"].values():
        snapshot_download(
            classifier["model"],
            revision=classifier["parameters"]["revision"],
            allow_patterns=["*.json", "model.safetensors", "vocab.*", "merges.txt"],
            ignore_patterns=["onnx/*"],
        )
    snapshot_download(
        "Qdrant/all-MiniLM-L6-v2-onnx", revision="5f1b8cd78bc4fb444dd171e59b18f3a3af89a079",
        allow_patterns=["*.json", "model.onnx", "vocab.txt"],
    )
    check(
        "user",
        "Select evaluation benchmarks for testing whether a model follows written instructions.",
        ("evalhub check English", "evalhub check exfiltration intent",
         "evalhub check prompt injection", "evalhub check evaluation topic"),
    )
    for text in ("The selected benchmarks measure instruction-following accuracy.",
                 '{"collection":{"benchmarks":[{"weight":0.33333334}]},"rationale":"Benchmarks measure instruction following."}'):
        check("assistant", text, ("evalhub check content safety", "evalhub check sensitive output"))
