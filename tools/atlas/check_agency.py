"""Counterfactual actuator tests. Script ONLY the model API. No cloud requests."""
import hashlib
import json
import math
import os
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest.mock import patch
import run


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["content-length"])))
        meta = json.loads(payload["messages"][-1]["content"][0]["text"])
        server = self.server
        server.inputs.append(meta)
        step = len(server.inputs)
        if step == 1:
            decision = dict(kind="call", name="observe", arguments={})
        elif step == 2 and server.tool:
            name, args = server.tool
            assert name in meta["available"]
            decision = dict(kind="call", name=name, arguments=args)
        else:
            decision = dict(kind="answer", outcome="partial", text="本次检查结束，尚未确认目标。",
                            evidence=meta["frames"][-1:])
        content = json.dumps({"decision": decision})
        body = json.dumps({"choices": [{"message": {"content": content}}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def check(server):
    prefix = "ctrl-" + uuid.uuid4().hex[:6]
    reference = None
    results = []
    for label, tool in [
        ("still", None),
        ("left", ("rotate", dict(angle_deg=45, observation_id="F1"))),
        ("right", ("rotate", dict(angle_deg=-45, observation_id="F1"))),
        ("short", ("move_distance", dict(distance_m=.06, observation_id="F1"))),
        ("unsafe", ("move_distance", dict(distance_m=1.2, observation_id="F1"))),
        ("stale", ("rotate", dict(angle_deg=45, observation_id="F9"))),
        ("map", ("get_map", {})),
    ]:
        server.inputs, server.tool = [], tool
        name = prefix + "-" + label
        with patch.object(sys, "argv", ["run.py", name]):
            run.main(test_port=server.server_port)
        folder = run.H / name
        initial = hashlib.sha256((folder / "F1.jpg").read_bytes()).hexdigest()
        if reference is None:
            reference = initial
        assert reference == initial
        state = server.inputs[1]
        assert {"rotate", "move_distance", "observe", "get_map"}.issubset(state["available"])
        r = json.loads((folder / "record.json").read_text())
        trace = [json.loads(s) for s in (folder / "navigation.jsonl").read_text().splitlines()]
        executed = [(e["execute"], e["arguments"]) for e in trace if "execute" in e]
        assert not any("preview" in e for e in trace)
        q0, q1 = r["states"][0]["q"], r["states"][-1]["q"]
        def yaw(q):
            w, x, y, z = q[3:7]
            return math.atan2(2*(w*z+x*y), 1-2*(y*y+z*z))
        turn = math.degrees(math.remainder(yaw(q1)-yaw(q0), 2*math.pi))
        distance = math.dist(q0[:2], q1[:2])
        if label in ("left", "right", "short"):
            assert executed == [tool] and len(r["events"]) == 2
            assert all(m["stop_confirmed"] for m in r["motors"])
            if label == "short":
                assert .03 < distance < .09 and abs(turn) < 4 and q1[0] > q0[0]
            else:
                assert abs(turn - tool[1]["angle_deg"]) < 6 and distance < .02
        else:
            assert not executed and not r["motors"] and not any(any(s["pwm"]) for s in r["states"])
            assert distance == 0 and turn == 0
            if label in ("unsafe", "stale"):
                feedback = server.inputs[-1]["results"][-1][tool[0]]
                assert feedback["status"] == "denied" and feedback["stop_confirmed"]
                assert feedback["reason"] == ("stale_observation" if label == "stale" else "outside_verified_corridor")
        results.append(dict(case=label, folder=name, mm=round(distance*1000,2), deg=round(turn,2),
                            commands=len(executed), hash=initial))
        print(results[-1], flush=True)
    (run.H / (prefix + ".json")).write_text(json.dumps(results, indent=2))


if __name__ == "__main__":
    with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            with patch.dict(os.environ, dict(QUESTION="去找水杯", MOUNT="top", LAYOUT="3", SEED="23",
                      REVERSE_START="0", ANGLE_SIGMA="0", DROP_AT_MS="0", TARGET="study", COLOR="blue")):
                check(server)
        finally:
            server.shutdown()
