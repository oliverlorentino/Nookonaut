#include "control.hpp"
#include <algorithm>
#include <cmath>

namespace nook {
bool Calibration::valid() const {
  if (!(track >= 70 && track <= 200 && clearance >= 150 && clearance <= 900))
    return false;
  for (int i = 0; i < 2; i++) {
    if (!(diameter[i] >= 35 && diameter[i] <= 65 && ticks[i] >= 100 &&
          ticks[i] <= 50000))
      return false;
    if ((encoderSign[i] != 1 && encoderSign[i] != -1) ||
        (motorSign[i] != 1 && motorSign[i] != -1))
      return false;
  }
  return true;
}

const char *Control::check(const Sensors &s, Ms now) const {
  if (s.late)
    return "control_overrun";
  if (s.bumped[0])
    return "bumper_left";
  if (s.bumped[1])
    return "bumper_right";
  if (!s.encoderOK)
    return "encoder_error";
  for (int i = 0; i < 3; i++) {
    if (s.at[i] <= 0 || now < s.at[i] || now - s.at[i] > 150 || s.mm[i] <= 0 ||
        s.mm[i] > 2000)
      return "range_invalid";
    if (s.mm[i] <= cfg.clearance)
      return "obstacle";
  }
  if (!s.online)
    return "disconnected";
  if (!cfg.enabled || !cfg.valid())
    return "monitor_only";
  return nullptr;
}

void Control::halt(const char *why, bool fault) {
  if (state.mode == Mode::Locked)
    return;
  ++state.generation;
  state.reason = why;
  state.mode = fault ? Mode::Locked : Mode::Stopping;
  state.duty[0] = state.duty[1] = 0;
  integral[0] = integral[1] = 0;
  deadline = 0;
  clearSince = -1;
}

void Control::tick(Ms now, const Sensors &s, bool stop, bool physicalReset,
                   const Command *cmd) {
  const Ms dt = previous < 0 ? 0 : now - previous;
  const bool calibrated = cfg.valid();
  const bool moving = state.mode == Mode::Moving;
  state.now = now;
  bool edge = false;
  bool implausible = false;
  for (int i = 0; i < 2; i++) {
    const int64_t ticks = previous < 0 ? 0 : s.count[i] - last[i];
    last[i] = s.count[i];
    if (ticks != 0) {
      edge = true;
      lastEdge[i] = now;
    }
    if (calibrated && dt > 0) {
      const float ds = ticks * cfg.encoderSign[i] * 3.14159265f *
                       cfg.diameter[i] / cfg.ticks[i];
      const float speed = ds / dt; // mm/ms = m/s
      state.velocity[i] += .25f * (speed - state.velocity[i]);
      if (std::abs(speed) > 0.6f || std::abs(state.velocity[i]) > 0.22f)
        implausible = true;
      if (moving || (!state.stopped && state.operation)) {
        wheel[i] += ds;
        state.distance = (wheel[0] + wheel[1]) * .0005f;
        state.yaw = (wheel[1] - wheel[0]) / cfg.track;
      }
    }
  }
  if (edge || previous < 0 || !s.encoderOK || moving || dt > 40)
    quietSince = now;
  previous = now;
  const bool stable = s.encoderOK && !moving && now - quietSince >= 200;
  if (stable && !state.stopped)
    state.stoppedAt = now;
  state.stopped = stable;
  state.inhibit = check(s, now);
  if (state.mode == Mode::Stopping && stable)
    state.mode = Mode::Idle;
  if (moving) {
    if (dt <= 0 || dt > 40)
      halt("control_overrun", true);
    else if (state.inhibit)
      halt(state.inhibit, true);
    else if (implausible)
      halt("overspeed", true);
    else if (now >= deadline || now - started >= 2000)
      halt("expired", true);
    else
      for (int i = 0; i < 2; i++) {
        if (now - lastEdge[i] > 250)
          halt("encoder_stall", true);
        if (now - started > 60 && state.velocity[i] * target[i] < -.00035f)
          halt("wrong_direction", true);
      }
  }
  if (stop) {
    halt("stop", false);
    return;
  }
  if (state.mode == Mode::Locked) {
    if (!stable || state.inhibit)
      clearSince = -1;
    else if (clearSince < 0)
      clearSince = now;
    else if (physicalReset && now - clearSince >= 500) {
      ++state.generation;
      state.mode = Mode::Idle;
      state.reason = "local_reset";
    }
    return;
  }
  if (cmd && state.mode != Mode::Stopping && !state.inhibit) {
    const Command &c = *cmd;
    const float half = c.angular * cfg.track * .0005f;
    const float left = c.linear - half, right = c.linear + half;
    const bool forward =
        c.linear >= .025f && c.linear <= .10f && left >= .02f && right >= .02f;
    const bool pivot = c.linear == 0 && std::abs(half) >= .02f;
    if (c.session == state.session && c.generation == state.generation &&
        c.seq > state.seq && c.lease && c.operation && c.issued >= 0 &&
        c.issued <= now && c.ttl > 0 && c.ttl <= 250 &&
        now - c.issued < c.ttl && std::isfinite(left) && std::isfinite(right) &&
        (forward || pivot) && std::abs(left) <= .10f &&
        std::abs(right) <= .10f && std::abs(c.angular) <= 1.2f &&
        ((moving && state.lease == c.lease && state.operation == c.operation &&
          left == target[0] && right == target[1]) ||
         (!moving && stable && c.lease != state.lease &&
          c.operation != state.operation))) {
      if (!moving) {
        started = now;
        state.stopped = false;
        state.stoppedAt = 0;
        state.mode = Mode::Moving;
        state.reason = "running";
        state.lease = c.lease;
        state.operation = c.operation;
        wheel[0] = wheel[1] = state.distance = state.yaw = 0;
        lastEdge[0] = lastEdge[1] = now;
        target[0] = left;
        target[1] = right;
      }
      state.seq = c.seq;
      deadline = c.issued + c.ttl;
    }
  }
  if (state.mode != Mode::Moving)
    return;
  for (int i = 0; i < 2; i++) {
    // Bounded PI with feed-forward. Do not wind up at the duty ceiling.
    const float error = target[i] - state.velocity[i];
    float u = 1.1f * target[i] + .7f * error + integral[i];
    if (std::abs(u) < .25f || u * error < 0)
      integral[i] = std::clamp(integral[i] + error * dt * .0015f, -.10f, .10f);
    float limit = std::min(.25f, .06f + .001f * (now - started));
    state.duty[i] = u * target[i] > 0
                        ? std::clamp(u, -limit, limit) * cfg.motorSign[i]
                        : 0.f;
  }
}
} // namespace nook
