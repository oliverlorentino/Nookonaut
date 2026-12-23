#pragma once
#include "control.hpp"
#include <cstddef>
#include <string>

namespace nook {
struct Sample {
  Status status;
  Sensors sensors;
};
struct Profile {
  std::string ssid, password, uri, headers, cert;
  bool paired = false;
};
enum class Packet { Reject, Stop, Velocity };
Packet decode(const char *data, int size, Command &command);
int encode(char *buf, size_t len, const Sample &value);
using Checksum = uint32_t (*)(uint32_t, const uint8_t *, uint32_t);
Calibration unpack(const uint8_t (&raw)[4096], Checksum crc32,
                   Profile &profile);
} // namespace nook
