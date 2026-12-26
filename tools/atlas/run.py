"""One isolated home episode. The phone and solver share only their actual messages."""

import json
import math
import os
import socket
import subprocess as sp
import sys
import threading
import time
import uuid
from contextlib import ExitStack
from pathlib import Path

from websockets.sync.client import connect

from physics import R1, cfg
from recorder import combine

ROOT = Path(__file__).resolve().parents[2]
H = Path(os.environ["H"]).resolve()
ADDR = "127.0.0.1:18743"


def channel(name, key, session=None):
    headers = {"Authorization": "Bearer " + key, "X-Nook-Channel": name}
    if session:
        headers["X-Nook-Session"] = session
    return connect(
        "ws://" + ADDR + "/ws",
        additional_headers=headers,
        proxy=None,
        compression=None,
        open_timeout=4,
        close_timeout=1,
    )


def pose(robot, estimate):
    # Mobile pose relative to the startup frame; no global sim translation.
    x, y, a = estimate
    c, s = math.cos(a), math.sin(a)
    p = math.radians(robot.c["camera_pitch_deg"])
    v, u = math.cos(p), math.sin(p)
    off = robot.c["phone_mm"][0] / 2000 - 0.017
    return [
        s,
        0,
        c,
        0,
        -c * u,
        v,
        s * u,
        0,
        -c * v,
        -u,
        s * v,
        0,
        x + 0.04 * c - off * s,
        0.14,
        -y - 0.04 * s - off * c,
        1,
    ]


def respond(robot, req, out, count):
    if set(req) == {"type", "packet"} and req["type"] == "tick":
        msg = req["packet"]
        if msg and msg.get("type") not in ("motion.set_velocity", "motion.stop"):
            raise ValueError("unsupported firmware packet")
        if count["started"] or msg:
            robot.tick(json.dumps(msg, separators=(",", ":")).encode())
        count["started"] = True
        return {"gyro_rad": robot.gyro_rad, "status": robot.st}
    if set(req) == {"type", "estimate"} and req["type"] == "shutter":
        count["images"] += 1
        path = out / ("P%d.jpg" % count["images"])
        robot.camera().save(path, quality=94)
        # Swift's geometry envelope gets the backend's estimate, never qpos.
        Path(str(path) + ".pose").write_text(json.dumps(pose(robot, req["estimate"])))
        if robot.stream[-1]["t"] != robot.ms:
            robot.stamp()
        return {"ready": True}
    raise ValueError("unsupported request")


def simulator(listener, out, placement, layout):
    with listener.accept()[0] as conn:
        robot = R1(placement, layout)
        count = {"started": False, "images": 0}
        try:
            with conn.makefile("rb") as f:
                for line in f:
                    reply = respond(robot, json.loads(line), out, count)
                    conn.sendall((json.dumps(reply, separators=(",", ":")) + "\n").encode())
        finally:
            # Continue the firmware clock through lease expiry on disconnect.
            if not robot.st["stop_confirmed"]:
                for _ in range(180):
                    robot.tick()
            if robot.stream[-1]["t"] != robot.ms:
                robot.stamp()
            (out / "physics.json").write_text(json.dumps({
                "states": robot.stream, "contacts": robot.bumps, "requests": count,
            }))
            robot.close()


def phone(out, token, question, cloud=True, stop_event=None):
    with ExitStack() as stack:
        swift = stack.enter_context(
            sp.Popen(
                [H / "phone", "live" if cloud else "local"],
                stdin=sp.PIPE,
                stdout=sp.PIPE,
                text=True,
                env={"PATH": os.environ["PATH"]},
            )
        )

        def packet(cmd):
            print(cmd, file=swift.stdin, flush=True)
            msg = swift.stdout.readline().strip()
            if not msg:
                raise RuntimeError("Swift packet rejected")
            return msg

        hello = packet("hello")
        session = json.loads(hello)["session"]
        ctl = stack.enter_context(channel("control", token, session))
        ctl.send(hello)

        def read(timeout=0.65):
            return json.loads(packet("in " + ctl.recv(timeout=timeout)))

        if read()["type"] != "ready":
            raise ValueError("No ready")
        n = 0
        answer = ""
        start = time.monotonic()
        heartbeat_at = start + 0.65
        ctl.send(packet("utterance " + question))
        while time.monotonic() - start < 115:
            if stop_event is not None and stop_event.is_set():
                break
            # A busy stream of pictures can keep recv() from ever timing out.
            # Media traffic does not refresh the separate control connection.
            if time.monotonic() >= heartbeat_at:
                ctl.send(packet("heartbeat"))
                heartbeat_at = time.monotonic() + 0.65
            try:
                msg = read(max(0.01, heartbeat_at - time.monotonic()))
            except TimeoutError:
                continue
            if msg["type"] == "capture":
                n += 1
                f = out / f"P{n}.jpg"
                if not f.exists():
                    raise RuntimeError("No fresh frame")
                with channel("media", token, session) as media:
                    time.sleep(0.01)
                    media.send(packet("frame " + str(f)).encode())
                    time.sleep(0.03)
            if msg["type"] == "speak":
                answer = msg["text"]
            if msg["type"] == "done":
                break
        ctl.send(packet("stop"))
        while True:
            a = read(timeout=3)
            if a["type"] == "stop.ack":
                break
        return answer, round(time.monotonic() - start, 2)


def main(test_port=None, stop_event=None):
    if stop_event is not None and test_port is None:
        raise ValueError("stop injection is local only")
    os.umask(0o077)
    runid = sys.argv[1] if len(sys.argv) > 1 else "trial-" + uuid.uuid4().hex[:6]
    if not runid.replace("-", "").isalnum():
        raise ValueError("bad run id")
    out = H / runid
    out.mkdir()
    placement = os.getenv("TARGET", "study")
    layout = int(os.getenv("LAYOUT", "0"))
    question = "帮我找一下蓝色马克杯，找到后告诉我它旁边有什么。"
    question = os.getenv("QUESTION", question)
    if os.getenv("COLOR") == "orange":
        question = question.replace("蓝色", "橙色")
    if os.getenv("COLOR", "blue") not in ("orange", "blue"):
        raise ValueError("COLOR: orange or blue")
    if not 0 <= layout <= 3 or placement not in ("study", "living", "desk", "console", "absent"):
        raise ValueError("unknown home")
    (out / "scene.json").write_text(
        json.dumps(
            {
                "config": cfg(),
                "placement": placement,
                "layout": layout,
                "question": question,
                "color": os.getenv("COLOR", "blue"),
            },
            ensure_ascii=False,
        )
    )
    calibration = {k: cfg()[k] for k in (
        "tof_height_mm", "tof_down_deg", "tof_angles_deg", "tof_max_mm",
        "encoder_ticks", "wheel_mm", "vfov_deg",
    )}
    calibration["tof_x_mm"] = cfg().get("tof_x_mm", 120)
    env = {
        "PATH": os.environ["PATH"],
        "NOOK_ADDR": ADDR,
        "NOOK_MODEL_MODE": "cloud",
        "NOOK_ATLAS_CONTEXT": os.getenv("ATLAS_CONTEXT", "full"),
        "NOOK_ATLAS_POLICY": os.getenv("ATLAS_POLICY", "c2"),
        "NOOK_MODEL_URL": "https://api.deepseek.com/chat/completions",
        "NOOK_MODEL_NAME": "deepseek-flash",
        "NOOK_MODEL_KEY": os.environ["DEEPSEEK_API_KEY"] if test_port is None else "",
        "NOOK_MODEL_USE_ENV_PROXY": "1",
        "NOOK_DEEPSEEK_FAST": "1",
        "NOOK_DATABASE_URL": f"host={os.environ['LAB']}/run user=postgres dbname=postgres sslmode=disable",
        "NOOK_BASE_SOCKET": str(out / "base.sock"),
        "NOOK_BASE_CALIBRATION": json.dumps(calibration),
        "NOOK_TRACE_DIR": str(out),
        "NOOK_DATA_DIR": str(out / "pair"),
        "NOOK_PROMPT_FILE": os.getenv("ATLAS_PROMPT", str(ROOT / "apps/backend/prompts/agent.md")),
        "NOOK_HOME_ID": "atlas-" + uuid.uuid4().hex,
    }
    env["NOOK_SIM_DATABASE_URL"] = env["NOOK_DATABASE_URL"]
    for k in ("HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "https_proxy"):
        if k in os.environ:
            env[k] = os.environ[k]
    if test_port is not None:
        env.update(NOOK_MODEL_MODE="local", NOOK_MODEL_NAME="control-fixture",
                   NOOK_MODEL_URL=f"http://127.0.0.1:{int(test_port)}/v1/chat/completions")
    exe = Path(os.environ.get("ATLAS_BACKEND", H / "atlasd"))
    with socket.socket(socket.AF_UNIX) as listener:
        listener.bind(str(out / "base.sock"))
        listener.listen(1)
        server = sp.Popen([exe], env=env)
        try:
            time.sleep(0.35)
            if server.poll() is not None:
                raise RuntimeError("gateway")
            code = sp.check_output([exe, "pair"], env=env, text=True).strip()
            with channel("pair", code) as ws:
                tok = json.loads(ws.recv(timeout=2))["token"]
            worker = threading.Thread(
                target=simulator, args=(listener, out, placement, layout), daemon=True
            )
            worker.start()
            try:
                answer, took = phone(out, tok, question, cloud=test_port is None, stop_event=stop_event)
            finally:
                worker.join(5)
            if worker.is_alive() or not (out / "physics.json").exists():
                raise RuntimeError("incomplete physics trace")
            combine(out)
            print(answer, took, flush=True)
            state = json.loads((out / "agent.jsonl").read_text().splitlines()[-1]).get("final")
            (out / "answer.json").write_text(
                json.dumps({"answer": answer, "seconds": took, "status": state}, ensure_ascii=False)
            )
            if stop_event is not None:
                assert stop_event.is_set() and not answer and state != "succeeded"
            elif state not in ("succeeded", "partial"):
                raise RuntimeError(state)
        finally:
            server.terminate()
            server.wait(timeout=6)


if __name__ == "__main__":
    main()
