"""MJCF generation. World geometry lives on the physics side only. SI units."""

import json
import math as m
import os
import xml.etree.ElementTree as ET
from pathlib import Path

import mujoco as mj
import numpy as np


def nums(v):
    return " ".join(str(round(float(k), 8)) for k in v)


def rgb(c):
    return nums([int(c[i : i + 2], 16) / 255 for i in (0, 2, 4)]) + " 1"


def cfg():
    c = json.loads(Path(__file__).with_name("r1.json").read_text())
    c["reverse_start"] = os.getenv("REVERSE_START") == "1"
    c["drop_at_ms"] = int(os.getenv("DROP_AT_MS", "0"))
    c["angular_sigma_deg"] = float(os.getenv("ANGLE_SIGMA", "0"))
    c["seed"] = int(os.getenv("SEED", c["seed"]))
    c["tof_max_mm"] = int(os.getenv("LIMIT_MM", c["tof_max_mm"]))
    if not 400 <= c["tof_max_mm"] <= 2000:
        raise ValueError("invalid GY-530 range")
    if os.getenv("MOUNT", "stock") == "raised":
        c.update(tof_height_mm=158, tof_down_deg=7.5)
    elif os.getenv("MOUNT") == "top":
        c.update(tof_height_mm=176, tof_down_deg=8.5, tof_x_mm=55)
    elif os.getenv("MOUNT", "stock") != "stock":
        raise ValueError("unknown mount")
    return c


def build(c, placement="study", layout=0):
    root = ET.fromstring("""<mujoco model="Nookonaut">
    <compiler angle="degree" inertiafromgeom="true"/>
    <option timestep="0.002" integrator="implicitfast" cone="elliptic" iterations="32" tolerance="1e-8" gravity="0 0 -9.81"/>
    <visual><global offwidth="1440" offheight="960"/><quality shadowsize="2048" offsamples="2" numslices="24" numstacks="12"/>
    <headlight ambient=".48 .48 .50" diffuse=".40 .40 .39" specular=".12 .12 .12"/>
    <map znear=".002" zfar="10" shadowscale="1.1" shadowclip="1.5"/></visual>
    <default><geom solref=".006 1" solimp=".95 .99 .001" margin=".00005" friction="0.85 .002 .0001" condim="3"/></default>
    <asset><texture type="skybox" builtin="gradient" rgb1=".68 .76 .84" rgb2=".92 .89 .82" width="128" height="128"/></asset>
    <worldbody><light pos="2 1.4 4" dir=".4 .3 -1" directional="true" castshadow="true" diffuse=".48 .46 .40" specular=".1 .1 .1"/></worldbody></mujoco>""")
    w = root.find("worldbody")

    def add(
        pos, sz, col, typ="box", ang=(0, 0, 0), b=None, hit=True, mass=0, name=None, group=None, **kw
    ):
        if b is None:
            b = w
        g = 0 if b is w else 2
        if group is not None:
            g = group
        attrs = {
            "type": typ,
            "pos": nums(pos),
            "size": nums(np.array(sz) / 2 if typ == "box" else sz),
            "rgba": rgb(col),
            "euler": nums(ang),
            "group": str(g),
        }
        if mass or b is not w:
            attrs["mass"] = str(mass)
        if name:
            attrs["name"] = name
        if not hit:
            attrs.update(contype="0", conaffinity="0")
        return ET.SubElement(b, "geom", **attrs, **kw)

    def decor(*a, **kw):
        return add(*a, hit=False, **kw)

    def cylinder(p, r, h, col, **kw):
        return add(p, [r, h / 2], col, "cylinder", **kw)

    oak, walnut, cream, ink, brass, teal = "B98256", "754739", "F3E4C9", "263340", "D69641", "296D6A"
    # Physical floor and narrow inlaid oak planks.
    add(
        (3, 1.95, -0.05),
        (6.4, 4.3, 0.1),
        "CC9F72",
        name="floor",
        friction=nums([c["friction"], 0.002, 0.0001]),
    )
    rng = np.random.default_rng(11 + layout)
    for i in range(20):
        for j in range(-1, 5):
            decor(
                (j * 1.47 + 0.45 + i % 2 * 0.68, i * 0.20 + 0.1, 0.00004),
                (1.466, 0.197, 0.00008),
                rng.choice(["DCB487", "D4AC82", "DEB88F", "E6C198", "DCB88E"]),
            )

    def wall(x, y, sx, sy, col):
        add((x, y, 1.22), (sx, sy, 2.44), col, group=1)
        decor((x, y, 0.055), (sx + 0.027, sy + 0.027, 0.11), "F8EDD8", group=1)

    for y in (0, 4):
        wall(3, y, 6.12, 0.12, "F0E5CF")
    for x in (0, 6):
        wall(x, 2, 0.12, 4, "CFDCD7" if x else "F5DCC1")
    a, b = [(1.42, 2.63), (0.72, 1.97), (1.17, 2.47), (1.0, 2.47)][layout]
    wall(2.86, a / 2, 0.14, a, "E2C8A5")
    wall(2.86, (4 + b) / 2, 0.14, 4 - b, "B6CBBF")
    add((2.86, (a + b) / 2, 2.23), (0.14, b - a, 0.42), cream, group=1)
    for y in (a, b):
        add((2.86, y, 1.01), (0.165, 0.055, 2.02), walnut, group=1)
    for x in (1.48, 4.6):
        decor((x, 3.916, 1.32), (1.63, 0.032, 1.55), "9BC4CF", group=1)
        for dx in [-0.82, 0, 0.82]:
            decor((x + dx, 3.89, 1.32), (0.043, 0.042, 1.61), cream, group=1)
        for z in [0.53, 1.36, 2.11]:
            decor((x, 3.89, z), (1.7, 0.06, 0.052), cream, group=1)
        for sign in [-1, 1]:
            for i in range(6):
                cylinder(
                    (x + sign * (0.84 + i * 0.045), 3.82, 0.0 + 1.22),
                    0.042,
                    2.23,
                    ["E7D4B8", "D0BCA1"][i % 2],
                    hit=False,
                    group=1,
                )

    def rug(x, y, sx, sy, col):
        decor((x, y, 0.00035), (sx, sy, 0.0005), col)
        for i in [1, -1]:
            for d in [0.04, 0.067]:
                decor((x + i * (sx / 2 - d), y, 0.0007), (0.012, sy, 0.0001), cream)
                decor((x, y + i * (sy / 2 - d), 0.0007), (sx, 0.012, 0.0001), cream)

    rug(1.42, 2.78, 1.95, 1.26, "BB7050")
    rug(4.52, 2.2, 2.26, 1.73, "759995")

    def plant(x, y, h):
        cylinder((x, y, h * 0.18), h * 0.16, h * 0.36, "B46543")
        cylinder((x, y, h * 0.335), h * 0.18, h * 0.08, "D2865F")
        for i in range(14):
            u = i * 2.4
            decor(
                (x + 0.14 * h * m.cos(u), y + 0.14 * h * m.sin(u), h * (0.55 + 0.09 * m.cos(i))),
                [0.065 * h, 0.026 * h, 0.35 * h],
                ["386E45", "70964D", "4B8051"][i % 3],
                "ellipsoid",
                ang=(0, 20 + 12 * (i % 3), m.degrees(u)),
            )

    def mug(x, y, z, col):
        cylinder((x, y, z + 0.064), 0.054, 0.128, col)
        cylinder((x, y, z + 0.1285), 0.045, 0.0015, "47352A", hit=False)
        for i in range(18):
            t = i * m.pi / 17
            decor(
                (x + 0.047 + 0.045 * m.sin(t), y, z + 0.068 + 0.039 * m.cos(t)), [0.009], col, "sphere"
            )

    def desk(x, y, sx, sy, h):
        add((x, y, h - 0.022), (sx, sy, 0.044), oak)
        for i in [-1, 1]:
            for j in [-1, 1]:
                add(
                    (x + i * (sx / 2 - 0.06), y + j * (sy / 2 - 0.055), (h - 0.044) / 2),
                    (0.054, 0.054, h - 0.044),
                    walnut,
                )

    def books(x, y, z):
        for i, color in enumerate([teal, cream, "CE5334"]):
            decor((x, y, z + 0.021 + i * 0.042), (0.234, 0.145, 0.042), color, ang=(0, 0, i * 5))
            decor((x, y, z + 0.021 + i * 0.042), (0.228, 0.147, 0.03), "F5E2BF", ang=(0, 0, i * 5))

    # Living area
    add((1.45, 3.49, 0.21), (1.83, 0.65, 0.35), "255452")
    for x in [0.86, 1.45, 2.04]:
        add((x, 3.44, 0.417), (0.576, 0.58, 0.124), "437D77")
        add((x, 3.717, 0.65), (0.576, 0.165, 0.55), "376862", ang=(-8, 0, 0))
    for x in [0.52, 2.38]:
        add((x, 3.47, 0.38), (0.158, 0.739, 0.54), teal)
    for x in [0.91, 1.97]:
        decor((x, 3.465, 0.665), (0.35, 0.186, 0.353), brass, ang=(-12, 18, 0))
    desk(1.39, 2.51, 0.91, 0.51, 0.305)
    books(1.16, 2.49, 0.305)
    mug(1.62, 2.38, 0.305, "FF7119")
    plant(0.36, 3.53, 0.89)
    # TV unit
    add((1.61, 0.264, 0.177), (1.62, 0.39, 0.35), oak)
    for x in [1.09, 1.61, 2.13]:
        decor((x, 0.466, 0.18), (0.502, 0.023, 0.282), cream)
        decor((x, 0.486, 0.24), (0.115, 0.02, 0.018), walnut)
    add((1.58, 0.183, 0.96), (1.36, 0.075, 0.78), ink)
    decor((1.58, 0.228, 0.96), (1.3, 0.02, 0.72), "384956")
    plant(0.382, 0.425, 0.74)
    # Study, low reading table and shelves.
    add((3.145, 2.97 - [0, 0, 0.17, 0.31][layout], 0.663), (0.36, 1.025, 1.326), walnut)
    for j in range(13):
        decor((3.34, 2.51 - [0, 0, 0.17, 0.31][layout] + 0.075 * j, 0.67), (0.04, 0.038, 1.3), oak)
    dy = -0.48 if layout in (1, 2) else 0.0
    add((4.66, 3.59, 0.225), (1.61, 0.558, 0.41), "A35636")
    add((4.66, 3.7, 0.602), (1.61, 0.29, 0.506), "C97F48")
    for x in (4.27, 5.05):
        add((x, 3.55, 0.44), (0.746, 0.5, 0.098), "D99555")
    desk(4.56, 2.98 + dy, 0.98, 0.51, 0.285)
    books(4.8, 2.92 + dy, 0.285)
    plant(5.64, 3.56, 1.07)
    add((5.71, 1.16, 0.668), (0.385, 1.69, 1.33), walnut)
    for row in range(4):
        for j in range(16):
            h = rng.uniform(0.17, 0.286)
            decor(
                (5.504, 0.434 + 0.096 * j, 0.059 + 0.32 * row + h / 2),
                (0.07, 0.086, h),
                rng.choice([cream, teal, "AE5638", brass, "576462"]),
            )
        decor((5.48, 1.16, 0.045 + 0.32 * row), (0.115, 1.69, 0.034), oak)
    desk(4.27, 0.445, 1.69, 0.62, 0.74)
    add((4.31, 0.39, 0.976), (0.731, 0.085, 0.436), ink)
    books(3.72, 0.56, 0.74)
    if placement != "absent":
        mx, my, mz = {
            "study": (4.54, 2.816 + dy, 0.285),
            "living": (1.357, 2.395, 0.305),
            "console": (1.82, 0.373, 0.352),
            "desk": (4.47, 0.68, 0.74),
        }[placement]
        mug(mx, my, mz, "0648FA")
    # R1. Origin at drive axle, x forward, y left. Masses include wheel assemblies.
    mm = 0.001
    d, axle, wb, trail = [c[k] * mm for k in ("wheel_mm", "axle_mm", "wheelbase_mm", "caster_trail_mm")]
    r = d / 2
    bot = ET.SubElement(
        w,
        "body",
        name="R1",
        pos=nums([0.56, 1.39, r + 0.001]),
        euler="0 0 180" if c.get("reverse_start") else "0 0 0",
    )
    ET.SubElement(bot, "freejoint")
    dark = "1D2733"

    def part(p, s, color, mass=0, **kw):
        return add(p, s, color, b=bot, hit=bool(mass), mass=mass, **kw)

    part(
        (0.049, 0, 0.021),
        np.array(c["deck_mm"]) * mm,
        dark,
        (c["base_g"] - 2 * 33 - 2 * 13 - 2 * 63) * 0.001,
    )
    part((0.049, 0, 0.036), np.array(c["battery_mm"]) * mm, "313C47", c["battery_g"] * mm)
    part((0.049, 0, 0.051), (0.076, 0.055, 0.005), "22846D", c["electronics_g"] * mm)
    for side in (-1, 1):
        part((0, 0.025 * side, 0), [0.012, 0.025], "9EA6AD", 0.063, typ="cylinder", ang=(90, 0, 0))
        part((0.05, side * 0.041, 0.039), (0.013, 0.012, 0.066), "E09739", c["mount_g"] * 0.0005)
        wheel = ET.SubElement(bot, "body", name="drive" + str(side), pos=nums([0, side * axle / 2, 0]))
        ET.SubElement(
            wheel,
            "joint",
            name="axle" + str(side),
            axis="0 1 0",
            damping="0.00005",
            frictionloss=".0009",
            armature="0.000015",
        )
        cylinder(
            (0, 0, 0),
            r,
            c["tire_mm"] * mm,
            "131A22",
            b=wheel,
            ang=(90, 0, 0),
            mass=0.033,
            friction=nums([c["friction"], 0.0004, 0.00002]),
        )
        cylinder((0, 0.0096 * side, 0), 0.018, 0.0012, "495467", b=wheel, ang=(90, 0, 0), hit=False)
        for k in range(5):
            decor((0, 0.0104 * side, 0), (0.033, 0.001, 0.0023), dark, ang=(0, 36 * k, 0), b=wheel)
        pivot = ET.SubElement(bot, "body", pos=nums([wb, 0.033 * side, 0]))
        ET.SubElement(pivot, "joint", axis="0 0 1", damping=".000013", armature=".000001")
        add((-trail / 2, 0, 0.012), (0.018, 0.014, 0.008), "919790", b=pivot, mass=0.005, hit=False)
        caster = ET.SubElement(pivot, "body", pos=nums([-trail, 0, c["caster_mm"] * 0.0005 - r]))
        ET.SubElement(caster, "joint", axis="0 1 0", damping=".000003", armature=".000001")
        cylinder(
            (0, 0, 0),
            c["caster_mm"] * 0.0005,
            0.009,
            "484B4C",
            ang=(90, 0, 0),
            b=caster,
            mass=0.008,
            friction=".36 .0002 .00001",
        )
        part(
            (0.119, side * 0.027, 0.017),
            (0.016, 0.014, 0.015),
            "DE8340",
            0.0008,
            name="bumper" + str(side),
        )
    for i in [-1, 0, 1]:
        ztof = c["tof_height_mm"] * 0.001 - r
        az = c["tof_angles_deg"][1 - i]
        tilt = c["tof_down_deg"]
        xx = c.get("tof_x_mm", 120) * 0.001
        if tilt:
            length = 0.021 if xx < 0.08 else ztof
            part((xx - 0.008, 0.034 * i, ztof - length / 2), (0.004, 0.004, length), "9EA6AD", 0.002)
        part((xx - 0.004, 0.034 * i, ztof), (0.005, 0.021, 0.012), "65458A", 0.001, ang=(0, tilt, az))
        part((xx - 0.001, 0.034 * i, ztof), (0.003, 0.011, 0.007), ink, ang=(0, tilt, az))
    h, width, depth = np.array(c["phone_mm"]) * mm
    if c["orientation"] == "landscape":
        h, width = width, h
    lens_y = width / 2 - 0.017
    z = c["phone_bottom_mm"] * 0.001 - r + h / 2
    pitch = c["camera_pitch_deg"]
    phone = ET.SubElement(bot, "body", name="iPhone", pos=nums([0.048, 0, z]), euler=f"0 {-pitch} 0")
    add((0, 0, 0), (depth, width, h), "374656", b=phone, mass=c["phone_g"] * mm)
    decor((-depth / 2 - 0.0004, 0, 0), (0.001, width - 0.004, h - 0.005), "092535", b=phone)
    for j in [-1, 1]:
        decor((-0.005, j * 0.013, 0.006), [0.001, 0.005, 0.009], "6CF1DA", "ellipsoid", b=phone)
        cylinder(
            (depth / 2 + 0.001, lens_y, j * 0.008 + h / 2 - 0.022),
            0.007,
            0.003,
            "152032",
            ang=(0, 90, 0),
            b=phone,
            hit=False,
        )
    ET.SubElement(
        phone,
        "camera",
        name="lens",
        pos=nums([depth / 2 + 0.004, lens_y, h / 2 - 0.014]),
        xyaxes="0 -1 0 0 0 1",
        fovy=str(c["vfov_deg"]),
    )
    ET.SubElement(bot, "site", name="imu", size=".001")
    ET.SubElement(ET.SubElement(root, "sensor"), "gyro", site="imu")
    act = ET.SubElement(root, "actuator")
    for j in [1, -1]:
        ET.SubElement(act, "motor", joint="axle" + str(j))
    return mj.MjModel.from_xml_string(ET.tostring(root, encoding="unicode"))
