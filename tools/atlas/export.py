"""Build offline replay including only the sensor stream, geometry and evidence."""

import base64
import json
import os
import sys
from pathlib import Path

from apartment import build, mj, np


def rounded(a):
    return np.round(a, 6).tolist()


def bundle(out):
    def read(name):
        return json.loads((out / name).read_text())

    scene = read("scene.json")
    rec = read("record.json")
    model = build(scene["config"], scene["placement"], scene["layout"])
    d = mj.MjData(model)
    meshes = []
    types = {
        int(getattr(mj.mjtGeom, "mjGEOM_" + k.upper())): k
        for k in ["sphere", "cylinder", "box", "ellipsoid"]
    }
    for i in range(model.ngeom):
        g = model.geom(i)
        p = g.pos.copy()
        s = g.size.copy()
        if g.group[0] == 1 and p[2] > 0.12:
            if s[2] < 1.1 or int(g.type[0]) != int(mj.mjtGeom.mjGEOM_BOX):
                continue
            p[2] = s[2] = 0.07
        if g.bodyid[0] == 0 and p[2] < 0.001 and p[2] > 0 and s[0] > 0.7 and s[1] < 0.10:
            left, right = max(-0.04, p[0] - s[0]), min(6.04, p[0] + s[0])
            if right <= left:
                continue
            s[0] = (right - left) / 2
            p[0] = (left + right) / 2
        color = "".join(f"{round(x * 255):02x}" for x in g.rgba[:3])
        meshes.append(
            [int(g.bodyid[0]), types[int(g.type[0])], color, rounded(s), rounded(p), rounded(g.quat)]
        )
    frames = []
    for a in rec["states"]:
        d.qpos[:] = a["q"]
        mj.mj_forward(model, d)
        frames.append(
            [
                a["t"],
                rounded(a["p"]),
                a["tof"],
                round(a["d"], 3),
                rounded(np.column_stack((d.xpos[1:], d.xquat[1:]))),
                a["state"],
                rounded(a["pwm"]),
            ]
        )
    outputs = [
        json.loads(line).get("output", {}) for line in (out / "agent.jsonl").read_text().splitlines()
    ]
    trace = [json.loads(line) for line in (out / "navigation.jsonl").read_text().splitlines()]
    offers = {e["candidate"]["target_id"]:e for e in trace if "candidate" in e}
    plans = []
    for entry in trace:
        if "execute" not in entry:
            continue
        name, args = entry["execute"], entry["arguments"]
        offer = offers.get(args.get("target_id"), {})
        if name in ("probe", "look_at"):
            title = ("直行试探 " if name == "probe" else "转向观察 ") + args["direction_id"]
        elif name == "rotate":
            a = args["angle_deg"]
            title = ("左转 " if a > 0 else "右转 ") + f"{abs(a):g}°"
        elif name == "move_distance":
            title = f"前进 {100*args['distance_m']:g} 厘米"
        else:
            title = "前往 " + args["target_id"]
        plans.append({
            "t": entry["t"], "name": title, "tool": name, "frame": entry["frame"],
            "path": [[p["X"],p["Y"]] for p in (offer.get("route") or [])],
        })
    for e in rec["events"]:
        fid = f"F{e['frame']}"
        e["image"] = base64.b64encode((out / (fid + ".jpg")).read_bytes()).decode()
        e["assessment"] = next(
            (
                o["assessment"]["target"]
                for o in outputs
                if o.get("assessment", {}).get("frame_id") == fid
            ),
            "unknown",
        )
    return {
        "title": out.name,
        "plans": plans,
        "mount":f"离地 {scene['config']['tof_height_mm']} mm，俯角 {scene['config']['tof_down_deg']}°，有效量程上限 {scene['config']['tof_max_mm']} mm",
        "reason": {"range_invalid":"无效测距。","obstacle":"近障锁定。","clearance":"行驶余量不足。"}.get(rec["finish"],""),
        "meshes": meshes,
        "frames": frames,
        "changes": rec["mapping"],
        "stations": rec["events"],
        "result": read("answer.json"),
        "contacts": rec["contacts"],
        "question": scene["question"],
    }


if __name__ == "__main__":
    base = Path(os.environ["H"])
    package = base / "package"
    js = (package / "build/three.min.js").read_text()
    license = (package / "LICENSE").read_text()
    content = json.dumps(
        [bundle(base / name) for name in sys.argv[1:]], ensure_ascii=False, separators=(",", ":")
    ).replace("<", "\\u003c")
    page = Path(__file__).with_name("player.html").read_text()
    (base / "Atlas.html").write_text(
        page.replace("@LIB@", "// " + license.replace("\n", "\n// ") + "\n" + js).replace(
            "@REPLAY@", content
        )
    )
