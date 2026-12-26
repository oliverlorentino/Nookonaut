#include "control.hpp"
#include <cassert>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <limits>
using namespace nook;
Calibration calibrated() {
  Calibration c;
  c.enabled = true;
  c.track = 128;
  c.ticks[0] = c.ticks[1] = 1000;
  return c;
}
struct Rig {
  Control ctrl;
  Command cmd{7, 1, 101, 102, 1, 310, 200, .06f, 0};
  Sensors s;
  Ms now = 0;
  explicit Rig(Calibration c = calibrated()) : ctrl(c, 7) {
    s.encoderOK = s.online = true;
    for (int &r : s.mm)
      r = 500;
    for (int i = 0; i < 30; i++)
      step();
  }
  const Status &status() const { return ctrl.status(); }
  void step(bool send = false, bool stop = false, bool reset = false) {
    now += 10;
    for (auto &t : s.at)
      t = now;
    ctrl.tick(now, s, stop, reset, send ? &cmd : nullptr);
    assert(std::abs(status().duty[0]) <= .25f &&
           std::abs(status().duty[1]) <= .25f);
    if (status().mode != Mode::Moving)
      assert(!status().duty[0] && !status().duty[1]);
  }
  void start() {
    step(true);
    assert(status().mode == Mode::Moving && !status().stopped);
  }
  void fault(const char *reason) {
    assert(status().mode == Mode::Locked &&
           std::strcmp(status().reason, reason) == 0);
  }
  void renew() {
    cmd.issued = now;
    ++cmd.seq;
    step(true);
  }
};
int main() {
  {
    Rig r(Calibration{});
    r.step(true);
    assert(r.status().mode == Mode::Idle);
  }
  for (int i = 0; i < 15; i++) {
    Rig r;
    auto &c = r.cmd;
    switch (i) {
    case 0:
      c.session++;
      break;
    case 1:
      c.generation++;
      break;
    case 2:
      c.seq = 0;
      break;
    case 3:
      c.operation = 0;
      break;
    case 4:
      c.lease = 0;
      break;
    case 5:
      c.ttl = 0;
      break;
    case 6:
      c.ttl = 251;
      break;
    case 7:
      c.issued++;
      break;
    case 8:
      c.issued -= c.ttl;
      break;
    case 9:
      c.linear = -.1f;
      break;
    case 10:
      c.linear = .2f;
      break;
    case 11:
      c.angular = 2;
      break;
    case 12:
      c.linear = std::numeric_limits<float>::quiet_NaN();
      break;
    case 13:
      c.angular = std::numeric_limits<float>::infinity();
      break;
    case 14:
      c.linear = 0;
      break;
    }
    r.step(true);
    assert(r.status().mode == Mode::Idle);
  }
  {
    Rig r;
    r.start();
    for (int i = 0; i < 19; i++) {
      r.cmd.issued = r.now;
      r.step(true);
    }
    assert(r.status().mode == Mode::Moving);
    r.renew();
    r.fault("expired");
  }
  {
    Rig r;
    r.start();
    r.cmd.operation++;
    r.renew();
    assert(r.status().seq == 1);
    r.cmd.operation--;
    r.cmd.lease++;
    r.renew();
    assert(r.status().seq == 1);
    r.cmd.lease--;
    r.cmd.linear = .08f;
    r.renew();
    assert(r.status().seq == 1);
  }
  {
    Rig r;
    r.start();
    for (int i = 0; i < 10; i++) {
      r.s.count[0] += 4;
      r.s.count[1] += 4;
      r.renew();
    }
    assert(std::abs(r.status().distance - .006032f) < .00001f);
    r.step(true, true);
    assert(r.status().mode == Mode::Stopping && !r.status().stopped);
    r.s.count[1] += 3;
    r.step();
    for (int i = 0; i < 19; i++)
      r.step();
    assert(!r.status().stopped);
    r.step();
    assert(r.status().stopped && r.status().stoppedAt == r.now);
    r.cmd.lease++;
    r.cmd.operation++;
    r.renew();
    assert(r.status().mode == Mode::Idle);
    r.cmd.generation++;
    r.renew();
    assert(r.status().mode == Mode::Moving);
  }
  {
    Rig r;
    r.cmd.angular = .8f;
    r.cmd.linear = 0;
    r.start();
    assert(r.status().duty[0] < 0 && r.status().duty[1] > 0);
    r.s.count[0] = -4;
    r.s.count[1] = 4;
    r.step();
    assert(r.status().yaw > 0 && r.status().distance == 0);
  }
  for (int i = 0; i < 3; i++) {
    Rig r;
    r.start();
    r.s.mm[i] = 300;
    r.renew();
    r.fault("obstacle");
    r.s.mm[i] = 500;
    for (int n = 0; n < 80; n++)
      r.renew();
    r.fault("obstacle");
    r.step(false, false, true);
    assert(r.status().mode == Mode::Idle);
    r.renew();
    assert(r.status().mode == Mode::Idle);
    Rig bad;
    bad.start();
    bad.s.mm[i] = 0;
    bad.step();
    bad.fault("range_invalid");
    Rig stale;
    stale.start();
    stale.s.at[i] -= 151;
    stale.ctrl.tick(320, stale.s, false, false, nullptr);
    stale.fault("range_invalid");
  }
  for (int i = 0; i < 2; i++) {
    Rig r;
    r.start();
    r.s.bumped[i] = true;
    r.step();
    r.fault(i ? "bumper_right" : "bumper_left");
  }
  {
    Rig r;
    r.start();
    r.s.online = false;
    r.step();
    r.fault("disconnected");
  }
  {
    Rig r;
    r.start();
    r.s.encoderOK = false;
    r.step();
    r.fault("encoder_error");
  }
  {
    Rig r;
    r.start();
    r.now += 50;
    r.step();
    r.fault("control_overrun");
  }
  {
    Rig r;
    r.start();
    for (int i = 0; i < 30; i++)
      r.renew();
    r.fault("encoder_stall");
  }
  {
    Rig r;
    r.start();
    r.s.count[0] += 80;
    r.step();
    r.fault("overspeed");
  }
  {
    Rig r;
    r.start();
    for (int i = 0; i < 10; i++) {
      r.s.count[0] -= 4;
      r.renew();
    }
    r.fault("wrong_direction");
  }
  {
    Rig r;
    r.start();
    for (int i = 0; i < 200; i++) {
      r.s.count[0] += 4;
      r.s.count[1] += 4;
      r.renew();
    }
    r.fault("expired");
  }
  {
    Rig r;
    for (int n = 0; n < 2; ++n) {
      r.renew();
      assert(r.status().mode == Mode::Moving);
      r.step(false, true);
      for (int k = 0; k < 21; k++)
        r.step();
      ++r.cmd.generation;
      ++r.cmd.operation;
      ++r.cmd.lease;
    }
    r.cmd.operation -= 2;
    r.cmd.lease -= 2;
    r.renew();
    assert(r.status().mode == Mode::Idle);
  }
  puts("R1 controller checks passed");
}
