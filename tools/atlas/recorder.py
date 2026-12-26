"""Offline only. Merge the backend trace with recorded physical poses after disconnect."""
import json
import shutil


def combine(out):
    trace = [json.loads(line) for line in (out / "navigation.jsonl").read_text().splitlines()]
    raw = json.loads((out / "physics.json").read_text())
    estimates = {e["estimate"]["t"]: e["estimate"] for e in trace if "estimate" in e}
    states = []
    for state in raw["states"]:
        if state["t"] in estimates:
            states.append({**state, **estimates[state["t"]]})
    readings = [e for e in trace if "reading" in e]
    frames = [e["capture"] for e in trace if "capture" in e and not e["preview_only"]]
    for i, n in enumerate(frames, 1):
        for ext in (".jpg", ".jpg.pose"):
            shutil.copyfile(out / f"P{n}{ext}", out / f"F{i}{ext}")
    record = {
        "states": states,
        "readings": [e["reading"] for e in readings],
        "mapping": [[e["reading"][0], e["changes"]] for e in readings if e["changes"]],
        "invalid": readings[-1]["invalid"] if readings else 0,
        "motors": [e["motor"] for e in trace if "motor" in e],
        "areas": [e["area"] for e in trace if "area" in e],
        "events": [e["event"] for e in trace if "event" in e],
        "finish": next((e["finish"] for e in trace if "finish" in e), ""),
        "origin": 120, "cell": 0.05, "contacts": raw["contacts"],
    }
    (out / "record.json").write_text(json.dumps(record, separators=(",", ":")))
