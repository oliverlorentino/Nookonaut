"""Offline physical and navigation regressions. No socket, DB, or model key."""

import os
import json
import unittest
from unittest.mock import patch

from physics import R1, m, np
from run import respond


class Drive(unittest.TestCase):
    def setUp(self):
        patcher = patch.dict(
            os.environ,
            {
                "MOUNT": "top",
                "REVERSE_START": "0",
                "SEED": "23",
                "LIMIT_MM": "2000",
                "ANGLE_SIGMA": "0",
                "DROP_AT_MS": "0",
            },
        )
        patcher.start()
        self.addCleanup(patcher.stop)
        self.b = R1()
        self.addCleanup(self.b.close)

    def test_dimensions_and_mass(self):
        with patch.dict(os.environ, {"MOUNT": "stock"}):
            b = R1()
        self.assertAlmostEqual(b.mo.body_subtreemass[1], 0.7576)
        self.assertAlmostEqual(b.d.subtree_com[1, 2], 0.0618, delta=0.001)
        self.assertAlmostEqual(b.d.cam_xpos[0, 2], 0.1437, delta=0.001)
        self.assertAlmostEqual(b.d.cam_xpos[0, 1] - b.origin[1], 0.0568, delta=0.001)
        self.assertAlmostEqual(b.mo.body("drive1").pos[1] - b.mo.body("drive-1").pos[1], 0.1286)
        self.assertEqual(b.mo.nq, 13)

    def inject(self, b, ticks, linear=.09, angular=0.0):
        # Fixed fixtures exercise the real codec and control watchdog.
        # No sampling or route decisions are made here.
        for i in range(ticks):
            packet = {}
            if i % 10 == 0:
                packet = dict(version=1, type="motion.set_velocity", device_id="NOOK-01",
                              session_id=1, generation=1, lease_id=1, operation_id=1,
                              seq=i // 10 + 1, issued_at_device_ms=b.ms, ttl_ms=200,
                              linear_mps=linear, angular_radps=angular)
            b.tick(json.dumps(packet).encode())
        b.tick(b'{"type":"motion.stop"}')
        for _ in range(160):
            if b.st["stop_confirmed"] and b.st["state"] != "stopping":
                break
            b.tick()
        self.assertEqual(b.st["duty"], [0, 0])
        self.assertTrue(b.st["stop_confirmed"])

    def test_drive_and_brake(self):
        b = self.b
        self.inject(b, 140)
        self.assertGreater(b.d.qpos[0] - b.origin[0], 0.095)
        self.assertGreater(len([a for a in b.stream if any(a["pwm"])]), 2)

    def test_turn(self):
        b = self.b
        self.inject(b, 101, 0, 1.1)
        self.assertAlmostEqual(b.yaw(), 1.2, delta=0.16)
        self.assertLess(np.linalg.norm(b.d.qpos[:2] - b.origin), 0.025)

    def fault(self, name, why):
        b = self.b
        b.fault = name
        self.inject(b, 130)
        self.assertIn(why, b.st["inhibit"] + b.st["reason"])

    def test_tof(self):
        self.fault("obstacle", "obstacle")

    def test_switch(self):
        self.fault("bumper", "bumper")

    def test_encoder(self):
        self.fault("stall", "encoder_stall")

    def test_stock_inhibits_missing_echo(self):
        with patch.dict(os.environ, {"MOUNT": "stock"}):
            b = R1()
        self.assertEqual(b.sensor[1], 0)
        self.inject(b, 10, 0, .6)
        self.assertIn("range_invalid", b.st["inhibit"] + b.st["reason"])
        self.assertTrue(all(not any(a["pwm"]) for a in b.stream))
        self.assertFalse(hasattr(b, "depth"))

    def test_missing_during_motion(self):
        b = self.b
        b.c["drop_at_ms"] = 1800
        self.inject(b, 40)
        self.assertTrue(any(any(a["pwm"]) for a in b.stream))
        self.assertEqual(b.st["state"], "locked")
        self.assertEqual(b.st["reason"], "range_invalid")

    def test_no_navigation_api(self):
        b = self.b
        count = {"started":False, "images":0}
        for req in ({"target_id":"V1"}, {"type":"tick", "packet":{"type":"navigate_to"}},
                    {"type":"tick","packet":{}, "map":{}}, {"type":"route"}):
            with self.assertRaises(ValueError):
                respond(b,req,None,count)
        self.assertEqual(b.ms,1500)
        data=respond(b,{"type":"tick","packet":{}},None,count)
        self.assertEqual(set(data),{"status","gyro_rad"})
        self.assertEqual(len(data["status"]["range_mm"]),3)
        self.assertFalse(set(data["status"]) & {"qpos","pose","map","target_id","route","next"})
        self.assertFalse(hasattr(b,"segment"))
        self.assertFalse(hasattr(b,"heading"))

    def test_lease(self):
        b = self.b
        b.tick(
            b'{"version":1,"type":"motion.set_velocity","device_id":"NOOK-01","session_id":1,"generation":1,"lease_id":1,"operation_id":1,"seq":1,"issued_at_device_ms":1500,"ttl_ms":200,"linear_mps":0.09,"angular_radps":0.0}'
        )
        self.assertEqual(b.st["state"], "moving")
        for _ in range(55):
            b.tick()
        self.assertNotEqual(b.st["state"], "moving")
        self.assertEqual(b.st["duty"], [0, 0])

if __name__ == "__main__":
    unittest.main()
