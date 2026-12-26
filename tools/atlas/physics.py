"""Only the sensor boundary and the recorder access MuJoCo state."""

import ctypes as C
import json
import os
from pathlib import Path

from PIL import Image

from apartment import build, cfg, m, mj, np


def sample_tof(model, data, c, rng):
    # One optical-axis range per module, no image depth. No object IDs or
    # surface normals are returned to navigation. Invalid status maps to 0.
    rot = data.xmat[1].reshape(3, 3)
    pitch = m.radians(c["tof_down_deg"])
    height = (c["tof_height_mm"] - c["wheel_mm"] / 2) * 0.001
    result = []
    for k, angle in zip((1, 0, -1), c["tof_angles_deg"]):
        # Sensitivity option: one bearing per device, unknown to the mapper.
        # Not a calibrated model of the VL53L0X optical response.
        az = m.radians(angle)
        if c.get("angular_sigma_deg"):
            dx, dy = np.deg2rad(
                np.clip(
                    rng.normal(0, c["angular_sigma_deg"], 2),
                    -c["tof_fov_deg"] / 2,
                    c["tof_fov_deg"] / 2,
                )
            )
            az += dx
            pitch = m.radians(c["tof_down_deg"]) + dy
        start = data.xpos[1] + rot @ np.array([c.get("tof_x_mm", 120) * 0.001, 0.034 * k, height])
        axis = rot @ np.array([m.cos(az) * m.cos(pitch), m.sin(az) * m.cos(pitch), -m.sin(pitch)])
        raw = (
            mj.mj_ray(
                model,
                data,
                start,
                axis,
                np.array([1, 1, 0, 0, 0, 0], np.uint8),
                1,
                -1,
                np.empty(1, np.int32),
            )
            * 1000
        )
        mm = int(round(raw + rng.normal(0, c["tof_sigma_mm"])))
        result.append(mm if 0 < raw <= c["tof_max_mm"] and 0 < mm <= c["tof_max_mm"] else 0)
    return np.array(result)


class R1:
    def __init__(self, placement="study", layout=0):
        self.c = c = cfg()
        self.mo = mo = build(c, placement, layout)
        self.d = d = mj.MjData(mo)
        self.lib = lib = C.CDLL(str(Path(os.environ["H"]) / "r1.so"))
        lib.setup.argtypes = [C.c_float, C.c_float, C.c_int, C.c_int]
        lib.tick.restype = C.c_char_p
        lib.tick.argtypes = [C.c_int] * 8 + [C.c_char_p]
        if not lib.setup(c["axle_mm"], c["wheel_mm"], c["encoder_ticks"], c["clearance_mm"]):
            raise ValueError(c)
        self.idx = [mo.joint("axle" + str(k)).qposadr[0] for k in [1, -1]]
        self.bumpers = [mo.geom("bumper" + str(k)).id for k in [1, -1]]
        self.r = c["wheel_mm"] / 2000
        self.ticks = c["encoder_ticks"]
        self.st = {"duty": [0, 0]}
        self.ms = 0
        self.renderer = None
        self.stream = []
        self.gyro_rad = 0.0
        self.sensor = np.zeros(3, dtype=int)
        self.sensor_at = 0
        self.rng = np.random.default_rng(c["seed"])
        self.fault = ""
        self.bumps = 0
        for i in range(150):
            self.tick()
        self.origin = d.qpos[:2].copy()
        self.stream = []
        self.gyro_rad = 0.0
        self.stamp()

    def stamp(self):
        self.stream.append(
            {
                "t": self.ms,
                "q": self.d.qpos.tolist(),
                "tof": self.sensor.tolist(),
                "state": self.st["state"],
                "pwm": self.st["duty"],
            }
        )

    def camera(self):
        if self.renderer is None:
            self.renderer = mj.Renderer(self.mo, 480, 800)
        self.renderer.update_scene(self.d, camera="lens")
        return Image.fromarray(self.renderer.render())

    def yaw(self):
        rot = self.d.xmat[1]
        return m.atan2(rot[3], rot[0])

    def tick(self, command=b"{}"):
        c, d = self.c, self.d
        old = self.st.get("ticks")
        omega = 0
        for _ in range(5):
            for j, i in enumerate(self.idx):
                # DC drive, back EMF, gearbox inertia, and dynamic braking at zero duty.
                d.ctrl[j] = c["motor_stall_nm"] * (
                    self.st["duty"][j] - d.qvel[i - 1] * self.r / c["free_speed_mps"]
                )
            mj.mj_step(self.mo, d)
            omega += d.sensordata[2] * 0.002
        self.ms += 10
        omega += m.radians(self.rng.normal(c["gyro_bias_dps"], c["gyro_noise_dps"])) * 0.01
        fresh = self.ms % c["tof_period_ms"] == 0
        if fresh:
            self.sensor = sample_tof(self.mo, d, c, self.rng)
            if self.ms == c["drop_at_ms"]:
                self.sensor[1] = 0
            self.sensor_at = self.ms
        bump = 0
        for con in d.contact:
            for i, idx in enumerate(self.bumpers):
                if idx in con.geom:
                    bump |= 1 << i
            if any(self.mo.geom_group[g] == 2 for g in con.geom) and all(g != 0 for g in con.geom):
                self.bumps += 1
        ticks = np.rint(d.qpos[self.idx] * self.ticks / (2 * m.pi)).astype(int)
        if self.fault == "obstacle":
            self.sensor[1] = 125
        if self.fault == "bumper":
            bump = 1
        if self.fault == "stall":
            ticks = old
        self.st = json.loads(
            self.lib.tick(self.ms, *ticks, *self.sensor, bump, self.sensor_at, command)
        )
        self.gyro_rad = omega
        if self.ms % 100 == 0:
            self.stamp()

    def close(self):
        if self.renderer:
            self.renderer.close()
