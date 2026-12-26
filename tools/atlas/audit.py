"""Offline scoring. Only this tool and the replay read both poses and ground truth."""

import json
import sys
from pathlib import Path

import numpy as np
from PIL import Image

import os
import subprocess


def doorway(scene, states):
    """Offline only. A conservative bound includes the phone and caster assemblies."""
    from apartment import build, mj
    model = build(scene["config"], scene["placement"], scene["layout"])
    data = mj.MjData(model)
    parts = model.geom_bodyid != 0
    boxes = model.geom_aabb[parts]

    def minimum_x(state):
        data.qpos[:] = state["q"]
        mj.mj_forward(model, data)
        # Project each local geometry bounding box onto world x.
        axis = data.geom_xmat[parts, :3]
        centers = data.geom_xpos[parts, 0] + (axis * boxes[:, :3]).sum(axis=1)
        return float(np.min(centers - (abs(axis) * boxes[:, 3:]).sum(axis=1)))

    # All four Atlas layouts use this divider and jamb width in apartment.py.
    far_edge = 2.86 + 0.165 / 2
    lower = [minimum_x(state) for state in states]
    return dict(door_far_edge_x_m=far_edge, final_min_body_x_m=round(lower[-1], 3),
                final_body_past_door=lower[-1] > far_edge,
                ever_whole_body_past_door=max(lower) > far_edge)


def inspect(path):
    def get(name):
        return json.loads((path / name).read_text())

    scene, r, answer = get("scene.json"), get("record.json"), get("answer.json")
    frames = r["states"]
    timed = [a["t"] for a in frames]
    assert np.all(np.diff(timed) >= 0)
    q = np.array([a["q"][:2] for a in frames])
    est = np.array([a["p"][:2] for a in frames])
    sign = -1 if scene["config"].get("reverse_start") else 1
    err = np.linalg.norm((q - q[0]) * sign - est, axis=1)
    # Reproduce every published grid edit from relative odometry and three
    # integers alone, without MuJoCo, image data or the ground truth poses.
    c = scene["config"]
    calibration = {k: c[k] for k in (
        "tof_height_mm", "tof_down_deg", "tof_angles_deg", "tof_max_mm",
        "encoder_ticks", "wheel_mm", "vfov_deg",
    )}
    calibration["tof_x_mm"] = c.get("tof_x_mm", 120)
    env = dict(os.environ, NOOK_REPLAY_TRACE=str((path / "navigation.jsonl").resolve()),
               NOOK_REPLAY_CALIBRATION=json.dumps(calibration))
    subprocess.run(["go", "test", "-buildvcs=false", "-count=1", "-run", "^TestTraceReplay$",
                    "./internal/navigation"], cwd=Path(__file__).resolve().parents[2] / "apps/backend",
                   env=env, check=True, stdout=sys.stderr)
    trace = [json.loads(line) for line in (path / "navigation.jsonl").read_text().splitlines()]
    assert [e["reading"] for e in trace if "reading" in e] == r["readings"]
    assert [[e["reading"][0], e["changes"]] for e in trace if e.get("changes")] == r["mapping"]
    for i, (t, pose, mm) in enumerate(r["readings"]):
        assert t == 1500 + 60 * i and len(mm) == 3
    assert sum(v == 0 for _,_,mm in r["readings"] for v in mm) == r["invalid"]
    grid = np.zeros(241 * 241, dtype=np.uint8)
    for _, change in r["mapping"]:
        z = np.array(change)
        grid[z // 3] = z % 3
    decisions = [json.loads(a) for a in (path / "agent.jsonl").read_text().splitlines()]
    assert decisions[-1]["final"] == answer["status"]
    sent = [
        d["event"]["evidence_id"]
        for d in decisions
        if d.get("event", {}).get("evidence_id", "").startswith("F")
    ]
    # Audit every motor interval against the exact model call, not the
    # position of a recommendation in a list. Rejections do not move.
    calls = []
    request = None
    for d in decisions:
        if "output" in d:
            request = d
        event = d.get("event", {})
        if not event.get("operation_id"):
            continue
        assert request
        action = request["output"].get("decision", request["output"])
        assert action["name"] == event["tool"] and action["name"] in request["available"]
        calls.append((action["name"], action["arguments"], event))
        request = None
    assert not any("preview" in e or e.get("preview_only") for e in trace)
    active = None
    used = 0
    current = None
    targets = {}
    for e in trace:
        if "event" in e:
            current = "F" + str(e["event"]["frame"])
            targets.clear()
            active = None
        if "candidate" in e:
            targets[e["candidate"]["target_id"]] = e["route"][-1]
        if "execute" in e:
            assert active is None and current == e["frame"]
            while used < len(calls) and not calls[used][2].get("evidence_id") and calls[used][:2] != (e["execute"], e["arguments"]):
                used += 1
            assert calls[used][:2] == (e["execute"], e["arguments"])
            used += 1
            active = e["execute"]
            if active in ("probe", "look_at"):
                assert e["arguments"]["direction_id"].startswith(current + ("-P" if active=="probe" else "-S"))
                choices = [d["motion_state"]["choices"] for d in decisions
                           if (d.get("motion_state") or {}).get("observation_id")==current and "choices" in d["motion_state"]]
                assert any(o["direction_id"]==e["arguments"]["direction_id"]
                           for c in choices for o in c["probe_options" if active=="probe" else "look_options"])
            elif active == "navigate_to":
                assert e["arguments"]["target_id"] in targets
                destination = targets[e["arguments"]["target_id"]]
                replanned = False
            else:
                assert e["arguments"]["observation_id"] == current
        if "replan" in e:
            assert active == "navigate_to" and not replanned
            assert e["target"] == destination == e["replan"][-1]
            replanned = True
        if "motor" in e:
            assert active
            if active in ("move_distance","probe"):
                assert e["motor"]["rad"] == 0
            if active in ("rotate","look_at"):
                assert e["motor"]["m"] == 0
    assert not any(c[2].get("evidence_id") for c in calls[used:])
    assert [e["motor"] for e in trace if "motor" in e] == r["motors"]
    assert sent == [f"F{s['frame']}" for s in r["events"]]
    for f in sent:
        with Image.open(path / (f + ".jpg")) as img:
            assert img.size == (800, 480)
            img.verify()
    valid_stops = all(m["stop_confirmed"] and not any(m["duty"]) for m in r["motors"])
    assert valid_stops and not any(frames[-1]["pwm"])
    seen = any(d.get("output", {}).get("assessment", {}).get("target") == "found" for d in decisions)
    if answer["status"] == "succeeded":
        assert seen and sent
        assert (
            sent[-1]
            in [
                d["output"].get("decision", d["output"])
                for d in decisions
                if d.get("output", {}).get("decision",d.get("output", {})).get("kind") == "answer"
            ][-1]["evidence"]
        )
    if scene["placement"] == "absent" and scene.get("color", "blue") == "blue":
        assert not seen and answer["status"] != "succeeded"
    return {
        "run": path.name,
        **doorway(scene, frames),
        "initial_mm": r["readings"][0][2],
        "samples": 3 * len(r["readings"]),
        "missing": r["invalid"],
        "motors_enabled": any(any(a["pwm"]) for a in frames),
        "reason": r["finish"],
        "grid_and_routes_reproduced": True,
        "executed_calls": sum("execute" in e for e in trace),
        "candidate_count": sum("candidate" in e for e in trace),
        "preview_count": sum("preview" in e for e in trace),
        "seconds": round((timed[-1] - timed[0]) / 1000, 2),
        "odometry_m": round(frames[-1]["d"], 3),
        "displacement_m": round(np.linalg.norm(q[-1] - q[0]), 3),
        "max_pose_error_cm": round(100 * err.max(), 2),
        "observed_m2": round(float(np.count_nonzero(grid) * r["cell"] ** 2), 3),
        "contacts": r["contacts"],
        "segments": len(r["motors"]),
        "confirmed_stops": valid_stops,
        "observations": len(sent),
        "result": answer["status"],
        "model_ms": sum(d.get("latency", 0) for d in decisions),
    }


if __name__ == "__main__":
    print(json.dumps([inspect(Path(p)) for p in sys.argv[1:]], ensure_ascii=False, indent=2))
