"""Replay saved replies through the model API only when the observations still match."""

import base64
import json
import os
from pathlib import Path
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest.mock import patch

import run


class Recorded(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["content-length"])))
        parts = payload["messages"][-1]["content"]
        meta = json.loads(parts[0]["text"])
        record = self.server.expected.pop(0)
        for key in ["available", "frames", "steps_left", "motion_state"]:
            if meta.get(key) != record.get(key):
                raise ValueError(f"input differs on {key}")
        images = [
            base64.b64decode(p["image_url"]["url"].split(",")[1])
            for p in parts if p["type"] == "image_url"
        ]
        expected = [
            (self.server.reference / f"{fid}.jpg").read_bytes()
            for fid in meta["frames"] or []
        ]
        if images != expected:
            raise ValueError("camera input differs")
        # Malformed JSON is deliberately not retained by the gateway.
        # Recreate that parser failure without supplying an action.
        content = "{" if record.get("error") == "invalid json" else json.dumps(record["output"], ensure_ascii=False)
        body = json.dumps({"choices": [{"message": {"content": content}}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def check(ref):
    scene = json.loads((ref / "scene.json").read_text())
    name = "recorded-" + uuid.uuid4().hex[:8]
    with ThreadingHTTPServer(("127.0.0.1", 0), Recorded) as server:
        server.reference = ref
        lines = (ref / "agent.jsonl").read_text().splitlines()
        server.expected = [x for x in map(json.loads, lines) if "latency" in x]
        if any("error" in x and x["error"] != "invalid json" for x in server.expected):
            raise ValueError("Use a completed episode. A network error cannot be replayed as a decision.")
        count = len(server.expected)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            settings = dict(
                QUESTION=scene["question"], MOUNT="top", LAYOUT=str(scene["layout"]),
                TARGET=scene["placement"], COLOR="blue", SEED=str(scene["config"]["seed"]),
                REVERSE_START="0", ANGLE_SIGMA="0", DROP_AT_MS="0", ATLAS_POLICY="c2",
            )
            with patch.dict(os.environ, settings), patch.object(sys, "argv", ["run.py", name]):
                run.main(test_port=server.server_port)
        finally:
            server.shutdown()
        assert not server.expected
    new = run.H / name
    actual = json.loads((new / "record.json").read_text())
    original = json.loads((ref / "record.json").read_text())
    for key in ["states", "motors", "mapping", "readings", "events"]:
        assert actual[key] == original[key], key
    for key in ["status", "answer"]:
        assert json.loads((new / "answer.json").read_text())[key] == json.loads((ref / "answer.json").read_text())[key]
    print(name, count, "matching observations and tool sets, all physics states match")


if __name__ == "__main__":
    check(Path(sys.argv[1]).resolve())
