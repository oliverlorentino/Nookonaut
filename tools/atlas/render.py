"""Reconstruct camera and exterior views from integrated rigid-body states."""

import bisect
import json
import math as m
import os
import subprocess as sp
import sys
from functools import lru_cache
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

from apartment import build, mj, np

out = Path(os.environ["H"]) / sys.argv[1]
rec = json.loads((out / "record.json").read_text())
scene = json.loads((out / "scene.json").read_text())
ans = json.loads((out / "answer.json").read_text())
states = rec["states"]
ts = np.array([a["t"] for a in states])
mo = build(scene["config"], scene["placement"], scene["layout"])
d = mj.MjData(mo)


def load(t):
    i = max(0, bisect.bisect_right(ts, t) - 1)
    a = states[i]
    q = np.array(a["q"])
    if i + 1 < len(ts):
        f = (t - ts[i]) / (ts[i + 1] - ts[i])
        qb = np.array(states[i + 1]["q"])
        if np.dot(q[3:7], qb[3:7]) < 0:
            qb[3:7] *= -1
        q += f * (qb - q)
    d.qpos[:] = q
    mj.mj_normalizeQuat(mo, d.qpos)
    mj.mj_forward(mo, d)
    return i, a


def exterior(r, az, el, dist):
    cam = mj.MjvCamera()
    cam.lookat[:] = d.xpos[1] + d.xmat[1].reshape(3, 3) @ np.array([0.046, 0, 0.052])
    cam.azimuth, cam.elevation, cam.distance = az, el, dist
    r.update_scene(d, camera=cam)
    # Section cut on the observer's side only. On-board images use full walls.
    for g in r.scene.geoms:
        if g.objtype != mj.mjtObj.mjOBJ_GEOM or g.objid < 0:
            continue
        if mo.geom_group[g.objid] == 1 and g.pos[2] > 0.12:
            if g.size[2] > 1.1 and g.type == mj.mjtGeom.mjGEOM_BOX:
                g.size[2] = 0.062
                g.pos[2] = 0.062
            else:
                g.pos[2] = -5
    return Image.fromarray(r.render())


if __name__ == "__main__" and len(sys.argv) == 2:
    with mj.Renderer(mo, 576, 848) as r:
        for i, (t, az, el, dist) in enumerate(
            [
                (1500, 145, -22, 0.425),
                (ts[-1] * 0.65, 85, -57, 2.3),
                (ts[-1], 50, -38, 1.5),
                (ts[-1] * 0.55, 107, -64, 3.7),
            ]
        ):
            load(t)
            exterior(r, az, el, dist).save(out / f"test{i}.jpg", quality=93)


@lru_cache(None)
def font(n, bold=True):
    name = "Bold" if bold else "Regular"
    return ImageFont.truetype(f"/usr/share/fonts/opentype/noto/NotoSansCJK-{name}.ttc", n, index=2)


def smooth(x):
    v = max(0, min(x, 1))
    return v * v * (3 - 2 * v)


def movie():
    fps = 15
    speed = 4 if ts[-1] > 15000 else 1
    duration = (ts[-1] - ts[0]) * 0.001 / speed
    trace = np.zeros((241, 241), np.uint8)
    delta = 0
    mint = "#73edd0"
    fog = "#a7b9c0"
    count = int(np.ceil(duration * fps))
    palette = np.array([[29, 44, 54], [137, 196, 188], [255, 175, 94]], dtype=np.uint8)
    with (
        mj.Renderer(mo, 580, 868) as top,
        mj.Renderer(mo, 276, 460) as lens,
        sp.Popen(
            [
                "ffmpeg",
                "-y",
                "-loglevel",
                "error",
                "-f",
                "rawvideo",
                "-pix_fmt",
                "rgb24",
                "-s",
                "1440x900",
                "-r",
                str(fps),
                "-i",
                "-",
                "-an",
                "-c:v",
                "libx264",
                "-threads",
                "2",
                "-preset",
                "veryfast",
                "-crf",
                "17",
                "-pix_fmt",
                "yuv420p",
                "-movflags",
                "+faststart",
                str(out / "home.mp4"),
            ],
            stdin=sp.PIPE,
        ) as ff,
    ):
        prev = None
        for j in range(count + fps * 5):
            t = min(ts[-1], ts[0] + j * 1000 * speed / fps)
            i, a = load(t)
            canvas = Image.new("RGB", (1440, 900), "#0e1921")
            pen = ImageDraw.Draw(canvas)

            def txt(x, y, s, n=20, col="#f4f8fc", b=True, anchor="lm", pen=pen):
                pen.text((x, y), s, font=font(n, b), fill=col, anchor=anchor)

            sec = (t - ts[0]) / 1000
            rem = (ts[-1] - t) / 1000
            if j <= count or prev is None:
                zoom = smooth((sec - 1.6) / 13)
                approach = smooth(rem / 15)
                az = 146 - 61 * zoom + 19 * m.sin(sec * 0.056)
                topimg = exterior(top, az, -22 - 35 * zoom, 0.45 + zoom * (0.63 + 1.01 * approach))
                lens.update_scene(d, camera="lens")
                fp = Image.fromarray(lens.render())
                prev = (topimg, fp)
            topimg, fp = prev
            canvas.paste(topimg, (36, 113))
            canvas.paste(fp, (940, 113))
            while delta < len(rec["mapping"]) and rec["mapping"][delta][0] <= t:
                z = np.array(rec["mapping"][delta][1])
                trace.ravel()[z // 3] = z % 3
                delta += 1
            patch = Image.fromarray(palette[trace[96:234, 84:168].T[::-1, :]]).resize(
                (460, 280), Image.Resampling.NEAREST
            )
            canvas.paste(patch, (940, 413))

            def pt(a):
                return (940 + (a["p"][0] * 20 + 24.5) * 10 / 3, 413 + (47.5 - a["p"][1] * 20) * 10 / 3)

            pen.line([pt(v) for v in states[: i + 1]] + [pt(a)], fill="#006760", width=4)
            x, y = pt(a)
            h = a["p"][2]
            for az, distance in zip(scene["config"]["tof_angles_deg"], a["tof"]):
                if distance <= 0:
                    continue
                direction = h + m.radians(az)
                start = scene["config"].get("tof_x_mm", 120) * 0.001
                side = m.copysign(0.034, az) if az else 0
                xx = x + (start * m.cos(h) - side * m.sin(h)) * 200 / 3
                yy = y - (start * m.sin(h) + side * m.cos(h)) * 200 / 3
                length = distance / 15 * m.cos(m.radians(scene["config"]["tof_down_deg"]))
                ex, ey = xx + length * m.cos(direction), yy - length * m.sin(direction)
                pen.line((xx, yy, ex, ey), fill="#ffe999", width=2)
                pen.ellipse((ex - 2, ey - 2, ex + 2, ey + 2), fill="#fff1aa")
            pen.ellipse((x - 7, y - 7, x + 7, y + 7), fill="#00434b", outline="white", width=2)
            pen.polygon(
                [
                    (x + u * m.cos(k), y - u * m.sin(k))
                    for u, k in [(15, h), (5, h - 1.6), (5, h + 1.6)]
                ],
                fill="#ff642f",
            )
            for x, y, w, s in [
                (52, 129, 198, "01    物理仿真  /  R1"),
                (956, 129, 192, "02    横装后置镜头"),
                (956, 428, 180, "03    Go 建图"),
            ]:
                pen.rounded_rectangle((x, y, x + w, y + 36), 9, fill="#11212b")
                txt(x + 12, y + 17, s, 17)
            txt(953, 673, "5 cm / 格     浅绿  估计空闲     橙色  回波     黄线  测距", 15, "#d8e6e5")
            txt(36, 50, "Nookonaut", 38, mint)
            txt(280, 52, "Go 后端探索", 32)
            txt(542, 53, scene["question"], 21, fog, False)
            txt(
                1400,
                53,
                f"仿真时间   {int(sec / 60):02}:{sec % 60:04.1f}    /    {speed}×",
                21,
                mint,
                anchor="rm",
            )
            pen.rounded_rectangle((36, 717, 1400, 862), 18, fill="#172833")
            done = [e for e in rec["events"] if e["t"] <= t]
            label = (
                "原位水平安装  /  无回波禁止运动"
                if not scene["config"]["tof_down_deg"]
                else "抬高下倾试验  /  假设地面有有效回波"
            )
            pen.rounded_rectangle((54, 631, 493, 674), 9, fill="#11212b")
            txt(70, 652, label, 19, mint)
            if t == ts[-1]:
                txt(
                    66,
                    754,
                    f"执行结果    /    取景 {len(done)} 次    ·    车轮已停    /    累计轮里程 {a['d']:.2f} m",
                    21,
                    mint,
                )
                if rec["finish"] == "range_invalid":
                    txt(66, 800, "测距无效，停止探索。", 25)
                    txt(66, 837, "原始返回  /  " + ans["answer"], 17, fog)
                for k in range(0, 0 if rec["finish"] == "range_invalid" else len(ans["answer"]), 48):
                    txt(66, 799 + 34 * (k // 48), ans["answer"][k : k + 48], 25)
                if out.name == "door":
                    txt(66, 839, "人工复核    /    F4 中蓝杯右侧有书，绿植在背景中。", 19, "#ffbf83")
            else:
                line = "起点环视，建立第一张局部地图"
                if done:
                    line = "未确认目标，沿已测空地前往下一观察点"
                if done and any(t < k["t"] < t + 9700 for k in rec["events"]):
                    line = "原地转向，重新取景"
                if rec["finish"] == "range_invalid":
                    line = "运动请求未获准，等待停车确认"
                txt(66, 757, f"搜索中    /    已提交 {len(done)} 次观察", 19, mint)
                txt(66, 809, line, 27)
                for k, (title, v) in enumerate(
                    [
                        ("左侧  /  mm", str(a["tof"][0] or "无回波")),
                        ("前方  /  mm", str(a["tof"][1] or "无回波")),
                        ("右侧  /  mm", str(a["tof"][2] or "无回波")),
                    ]
                ):
                    xx = 771 + 205 * k
                    txt(xx, 756, title, 18, fog)
                    txt(xx, 805, v, 28)
            pen.rectangle((36, 878, 1400, 881), fill="#32414a")
            pen.rectangle((36, 878, 36 + 1364 * min(1, j / count), 881), fill=mint)
            ff.stdin.write(canvas.tobytes())
            if j % 90 == 0:
                print(j, count, flush=True)
        ff.stdin.close()
        if ff.wait():
            raise RuntimeError("ffmpeg")


if __name__ == "__main__" and len(sys.argv) > 2:
    movie()
