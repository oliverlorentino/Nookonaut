#include "codec.hpp"
#include "cJSON.h"
#include <cmath>
#include <cstdio>
#include <cstring>
#include <memory>
namespace nook {
namespace {
using Json = std::unique_ptr<cJSON, decltype(&cJSON_Delete)>;
Json parse(const char *data, size_t len) {
  const char *end = nullptr;
  Json v(cJSON_ParseWithLengthOpts(data, len, &end, false), cJSON_Delete);
  if (!cJSON_IsObject(v.get()) || end != data + len)
    v.reset();
  return v;
}
cJSON *get(cJSON *j, const char *k) {
  return cJSON_GetObjectItemCaseSensitive(j, k);
}
std::string str(cJSON *j, const char *k) {
  auto p = get(j, k);
  return cJSON_IsString(p) ? p->valuestring : "";
}
bool number(cJSON *j, const char *k, double low, double high, double &out) {
  auto p = get(j, k);
  if (!cJSON_IsNumber(p) || !std::isfinite(p->valuedouble) ||
      p->valuedouble < low || p->valuedouble > high)
    return false;
  out = p->valuedouble;
  return true;
}
template <class T>
bool integer(cJSON *j, const char *k, T &dst, double low = 1,
             double high = UINT32_MAX) {
  double n;
  if (!number(j, k, low, high, n) || std::floor(n) != n)
    return false;
  dst = static_cast<T>(n);
  return true;
}

} // namespace
Packet decode(const char *data, int size, Command &c) {
  if (size <= 0 || size > 512 || memchr(data, 0, size))
    return Packet::Reject;
  // Commands have only ASCII field names and fixed string tokens.
  if (memchr(data, '\\', size))
    return Packet::Reject;
  auto json = parse(data, size);
  auto j = json.get();
  if (!j)
    return Packet::Reject;
  const auto type = str(j, "type");
  if (type == "motion.stop") {
    return Packet::Stop;
  }

  int version;
  double v, w;
  if (type != "motion.set_velocity" || cJSON_GetArraySize(j) != 12 ||
      !integer(j, "version", version, 1, 1) ||
      str(j, "device_id") != "NOOK-01" ||
      !integer(j, "session_id", c.session) ||
      !integer(j, "generation", c.generation) ||
      !integer(j, "lease_id", c.lease) ||
      !integer(j, "operation_id", c.operation) || !integer(j, "seq", c.seq) ||
      !integer(j, "issued_at_device_ms", c.issued, 0, 9007199254740991.0) ||
      !integer(j, "ttl_ms", c.ttl, 1, 250) ||
      !number(j, "linear_mps", 0, .10, v) ||
      !number(j, "angular_radps", -1.2, 1.2, w))
    return Packet::Reject;
  c.linear = v;
  c.angular = w;
  return Packet::Velocity;
}
int encode(char *buf, size_t len, const Sample &value) {
  const auto &s = value.status;
  const auto &h = value.sensors;
  const char *modes[] = {"idle", "moving", "stopping", "locked"};
  return snprintf(
      buf, len,
      "{\"version\":1,\"type\":\"motion.status\",\"device_id\":\"NOOK-01\","
      "\"session_id\":%u,"
      "\"generation\":%u,\"lease_id\":%u,\"operation_id\":%u,\"seq\":%u,"
      "\"device_ms\":%lld,"
      "\"state\":\"%s\",\"reason\":\"%s\",\"inhibit\":\"%s\",\"stop_"
      "confirmed\":%s,\"stopped_at_ms\":%lld,"
      "\"ticks\":[%lld,%lld],\"velocity_mps\":[%.4f,%.4f],\"duty\":[%.3f,%.3f],"
      "\"actual_m\":%.5f,\"yaw_rad\":%.5f,\"range_mm\":[%d,%d,%d],\"range_at_"
      "ms\":[%lld,%lld,%lld],\"bumper\":[%d,%d]}",
      unsigned(s.session), unsigned(s.generation), unsigned(s.lease),
      unsigned(s.operation), unsigned(s.seq), (long long)s.now,
      modes[int(s.mode)], s.reason, s.inhibit ? s.inhibit : "",
      s.stopped ? "true" : "false", (long long)s.stoppedAt,
      (long long)h.count[0], (long long)h.count[1], s.velocity[0],
      s.velocity[1], s.duty[0], s.duty[1], s.distance, s.yaw, h.mm[0], h.mm[1],
      h.mm[2], (long long)h.at[0], (long long)h.at[1], (long long)h.at[2],
      h.bumped[0], h.bumped[1]);
}
Calibration unpack(const uint8_t (&raw)[4096], Checksum crc32,
                   Profile &profile) {
  profile = {};
  Calibration cfg;
  if (memcmp(raw, "NR1A", 4) != 0)
    return cfg;
  uint32_t len, crc;
  memcpy(&len, raw + 4, 4);
  memcpy(&crc, raw + 8, 4);
  if (!len || len > sizeof(raw) - 12 || crc32(0, raw + 12, len) != crc)
    return cfg;
  auto doc = parse(reinterpret_cast<const char *>(raw + 12), len);
  auto j = doc.get();
  if (!j)
    return cfg;
  profile.ssid = str(j, "ssid");
  profile.password = str(j, "password");
  profile.cert = str(j, "cert");
  profile.uri = str(j, "url");
  auto key = str(j, "token");
  if (profile.ssid.empty() || profile.ssid.size() > 32 ||
      profile.password.size() < 8 || profile.password.size() > 63 ||
      key.size() != 64 ||
      key.find_first_not_of("0123456789abcdef") != std::string::npos ||
      profile.uri.rfind("wss://", 0) != 0 || profile.cert.empty())
    return cfg;
  profile.headers = "Authorization: Bearer " + key + "\r\n";
  profile.paired = true;
  if (!cJSON_IsBool(get(j, "pressed_low")))
    return cfg;
  cfg.pressedLow = cJSON_IsTrue(get(j, "pressed_low"));
  double track, l, r;
  if (!number(j, "track_mm", 70, 200, track) ||
      !number(j, "left_mm", 35, 65, l) || !number(j, "right_mm", 35, 65, r) ||
      !integer(j, "left_ticks", cfg.ticks[0], 100, 50000) ||
      !integer(j, "right_ticks", cfg.ticks[1], 100, 50000) ||
      !integer(j, "left_encoder", cfg.encoderSign[0], -1, 1) ||
      !integer(j, "right_encoder", cfg.encoderSign[1], -1, 1) ||
      !integer(j, "left_motor", cfg.motorSign[0], -1, 1) ||
      !integer(j, "right_motor", cfg.motorSign[1], -1, 1) ||
      !integer(j, "stop_mm", cfg.clearance, 150, 900))
    return cfg;
  cfg.track = track;
  cfg.diameter[0] = l;
  cfg.diameter[1] = r;
  cfg.enabled = cfg.valid() && cJSON_IsTrue(get(j, "bench_enabled"));
  return cfg;
}
} // namespace nook
