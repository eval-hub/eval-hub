"""Controlled, stateless Chat Completions server for generation E2E tests."""
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

OUTCOMES = json.loads(os.environ["GENERATION_FIXTURE_OUTPUTS"])


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def reply(self, status, value):
        body = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self.reply(200 if self.path == "/health" else 404, {})

    def do_POST(self):
        if self.path != "/v1/chat/completions":
            return self.reply(404, {})
        try:
            request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            scenario = request["model"]
            if scenario not in OUTCOMES:
                return self.reply(400, {})
            print("fixture invocation " + scenario, flush=True)
            messages = request["messages"]
            assistant = {"role": "assistant"}
            finish = "tool_calls"
            results = [json.loads(item["content"]) for item in messages if item["role"] == "tool"]
            if not results:
                assistant["tool_calls"] = [{
                    "id": "catalog",
                    "type": "function",
                    "function": {"name": "search_benchmarks", "arguments": '{"limit":1}'},
                }]
            else:
                entry = results[-1]["items"][0]
                benchmark = {"provider_id": entry["provider_id"], "id": entry["id"]}
                assistant["content"] = json.dumps({
                    "collection": {
                        "name": "Generation policy check",
                        "description": "Checks the requested model behavior.",
                        "domains": entry.get("domains") or ["instruction_following"],
                        "benchmarks": [benchmark],
                    },
                    "rationale": OUTCOMES[scenario] or "The benchmark matches the evaluation goal.",
                    "explanation": {
                        "selected_benchmarks": [dict(benchmark, reason="It measures the requested behavior.")],
                        "rejected_benchmarks": [],
                    },
                })
                finish = "stop"
            return self.reply(200, {"choices": [{"message": assistant, "finish_reason": finish}]})
        except (KeyError, ValueError, IndexError, TypeError):
            return self.reply(400, {})


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 8000), Handler).serve_forever()
