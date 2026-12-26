"""Counterfactual actuator tests. Script ONLY the model API. No cloud requests."""
import hashlib
import json
import math
import os
import sys
import threading
import uuid
import time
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
        elif step == 3 and server.destination:
            targets = meta["motion_state"]["choices"]["navigation_targets"]
            assert "navigate_to" in meta["available"] and len(targets) >= 2
            picked = targets[server.destination - 1]
            decision = dict(kind="call", name="navigate_to", arguments=dict(target_id=picked["target_id"]))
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
    endpoints = []
    for label, tool in [
        ("still", None),
        ("left", ("look_at", dict(direction_id="F1-S3"))),
        ("right", ("look_at", dict(direction_id="F1-S13"))),
        ("short", ("probe", dict(direction_id="F1-P1"))),
        ("unsafe", ("probe", dict(direction_id="F1-S3"))),
        ("stale", ("look_at", dict(direction_id="F9-S3"))),
        ("map", ("get_map", {})),
        ("dest1", ("look_at", dict(direction_id="F1-S11"))),
        ("dest2", ("look_at", dict(direction_id="F1-S11"))),
        ("stop", ("probe", dict(direction_id="F1-P1"))),
    ]:
        server.inputs, server.tool = [], tool
        server.destination = int(label[-1]) if label.startswith("dest") else 0
        name = prefix + "-" + label
        with patch.object(sys, "argv", ["run.py", name]):
            if label == "stop":
                # Hold one sensor reply while the Swift client transmits a real
                # stop. Do not synthesize a stop packet at the virtual base.
                started = threading.Event()
                original = run.respond
                packets = []
                def monitor(robot, req, out, count):
                    reply = original(robot, req, out, count)
                    if req.get("packet"):
                        packets.append(req["packet"]["type"])
                    if any(robot.st["duty"]) and not started.is_set():
                        started.set()
                        time.sleep(.82)
                    return reply
                with patch.object(run, "respond", monitor):
                    run.main(test_port=server.server_port, stop_event=started)
            else:
                run.main(test_port=server.server_port)
        folder = run.H / name
        initial = hashlib.sha256((folder / "F1.jpg").read_bytes()).hexdigest()
        if reference is None:
            reference = initial
        assert reference == initial
        state = server.inputs[1]
        assert {"probe", "look_at", "observe", "get_map"}.issubset(state["available"])
        assert not {"move_distance","rotate","navigate_to"}.intersection(state["available"])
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
        if server.destination:
            candidates = server.inputs[2]["motion_state"]["choices"]["navigation_targets"]
            if server.destination == 1:
                first_set = candidates
            assert candidates == first_set
            goal = candidates[server.destination-1]
            assert executed == [tool, ("navigate_to", {"target_id":goal["target_id"]})]
            end = (q1[0]-q0[0], q1[1]-q0[1])
            assert math.dist(end, (goal["x_m"],goal["y_m"])) < .09, (end, goal)
            endpoints.append(end)
        elif label == "stop":
            assert packets == ["motion.set_velocity","motion.stop"], packets
            assert not any(r["states"][-1]["pwm"]) and len(server.inputs) == 2
            assert any(e.get("emergency_stop",{}).get("stop_confirmed") for e in trace)
        elif label in ("left", "right", "short"):
            assert executed == [tool] and len(r["events"]) == 2
            assert all(m["stop_confirmed"] for m in r["motors"])
            if label == "short":
                assert .18 < distance < .42 and len(r["motors"])>=2 and abs(turn) < 4 and q1[0] > q0[0]
            else:
                assert abs(turn - (45 if label=="left" else -45)) < 6 and distance < .02
        else:
            assert not executed and not r["motors"] and not any(any(s["pwm"]) for s in r["states"])
            assert distance == 0 and turn == 0
            if label in ("unsafe", "stale"):
                feedback = server.inputs[-1]["results"][-1][tool[0]]
                assert feedback["status"] == "denied" and feedback["stop_confirmed"]
                assert feedback["reason"] == ("unknown_or_repeated_direction" if label == "stale" else "unknown_or_unsafe_probe")
        results.append(dict(case=label, folder=name, mm=round(distance*1000,2), deg=round(turn,2),
                            commands=len(executed), hash=initial))
        print(results[-1], flush=True)
    assert math.dist(*endpoints) > .25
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
