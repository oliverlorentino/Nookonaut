#pragma once
#include <cstdint>

namespace nook {
using Ms = int64_t;
struct Calibration {
  bool enabled = false;
  float diameter[2] = {48, 48}, track = 0;
  int ticks[2] = {}, encoderSign[2] = {1, 1}, motorSign[2] = {1, 1};
  int clearance = 300;
  bool pressedLow = true;
  bool valid() const;
};
struct Sensors {
  int64_t count[2] = {};
  int mm[3] = {};
  Ms at[3] = {};
  bool bumped[2] = {}, encoderOK = false, online = false, late = false;
};
struct Command {
  uint32_t session = 0, generation = 0, lease = 0, operation = 0, seq = 0;
  Ms issued = 0;
  int ttl = 0;
  float linear = 0, angular = 0;
};
enum class Mode { Idle, Moving, Stopping, Locked };
struct Status {
  Mode mode = Mode::Idle;
  const char *reason = "boot";
  const char *inhibit = "startup";
  Ms now = 0, stoppedAt = 0;
  uint32_t session = 0, generation = 1, lease = 0, operation = 0, seq = 0;
  float velocity[2] = {}, duty[2] = {}, distance = 0, yaw = 0;
  bool stopped = false;
};
class Control {
  Calibration cfg;
  Status state;
  Ms deadline = 0, started = 0, previous = -1, quietSince = 0, clearSince = -1;
  Ms lastEdge[2] = {};
  int64_t last[2] = {};
  float target[2] = {}, integral[2] = {}, wheel[2] = {};
  void halt(const char *why, bool fault);
  const char *check(const Sensors &s, Ms now) const;

public:
  Control(Calibration cal, uint32_t boot) : cfg(cal) { state.session = boot; }
  const Status &status() const { return state; }
  void tick(Ms now, const Sensors &s, bool stop, bool physicalReset,
            const Command *cmd);
};
} // namespace nook
