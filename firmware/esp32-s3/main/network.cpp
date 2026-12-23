#include "cJSON.h"
#include "device.hpp"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_netif.h"
#include "esp_partition.h"
#include "esp_rom_crc.h"
#include "esp_websocket_client.h"
#include "esp_wifi.h"
#include "nvs_flash.h"
#include <cmath>
#include <cstdio>
#include <cstring>
#include <memory>
#include <string>

namespace nook {
namespace {
struct Profile {
  std::string ssid, password, uri, headers, cert;
  bool paired = false;
} profile;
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

void receive(const char *data, int size) {
  if (size <= 0 || size > 512 || memchr(data, 0, size))
    return;
  auto json = parse(data, size);
  auto j = json.get();
  if (!j)
    return;
  const auto type = str(j, "type");
  if (type == "motion.stop") {
    stopRequested = true;
    return;
  }
  Command c;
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
    return;
  c.linear = v;
  c.angular = w;
  xQueueOverwrite(commands, &c);
}
void disconnected() {
  if (linked.exchange(false))
    stopRequested = true;
}
void onSocket(void *, esp_event_base_t, int32_t event, void *arg) {
  auto d = static_cast<esp_websocket_event_data_t *>(arg);
  switch (event) {
  case WEBSOCKET_EVENT_CONNECTED:
    linked = true;
    break;
  case WEBSOCKET_EVENT_CLOSED:
  case WEBSOCKET_EVENT_DISCONNECTED:
  case WEBSOCKET_EVENT_ERROR:
    disconnected();
    break;
  case WEBSOCKET_EVENT_DATA:
    if (d->op_code == 1 && d->fin && d->payload_offset == 0 &&
        d->data_len == d->payload_len)
      receive(d->data_ptr, d->data_len);
    break;
  }
}
void wifiEvent(void *, esp_event_base_t, int32_t id, void *) {
  if (id == WIFI_EVENT_STA_DISCONNECTED) {
    disconnected();
    esp_wifi_connect();
  }
  if (id == WIFI_EVENT_STA_START)
    esp_wifi_connect();
}
esp_websocket_client_handle_t start() {
  ESP_ERROR_CHECK(nvs_flash_init());
  ESP_ERROR_CHECK(esp_netif_init());
  ESP_ERROR_CHECK(esp_event_loop_create_default());
  esp_netif_create_default_wifi_sta();
  wifi_init_config_t init = WIFI_INIT_CONFIG_DEFAULT();
  ESP_ERROR_CHECK(esp_wifi_init(&init));
  ESP_ERROR_CHECK(esp_wifi_set_storage(WIFI_STORAGE_RAM));
  ESP_ERROR_CHECK(esp_event_handler_register(WIFI_EVENT, ESP_EVENT_ANY_ID,
                                             wifiEvent, nullptr));
  wifi_config_t wifi{};
  memcpy(wifi.sta.ssid, profile.ssid.data(), profile.ssid.size());
  memcpy(wifi.sta.password, profile.password.data(), profile.password.size());
  wifi.sta.threshold.authmode = WIFI_AUTH_WPA2_PSK;
  ESP_ERROR_CHECK(esp_wifi_set_mode(WIFI_MODE_STA));
  ESP_ERROR_CHECK(esp_wifi_set_config(WIFI_IF_STA, &wifi));
  ESP_ERROR_CHECK(esp_wifi_start());
  ESP_ERROR_CHECK(esp_wifi_set_ps(WIFI_PS_NONE));
  esp_websocket_client_config_t cfg{};
  cfg.uri = profile.uri.c_str();
  cfg.cert_pem = profile.cert.c_str();
  cfg.cert_common_name = "nookbench.local";
  cfg.headers = profile.headers.c_str();
  cfg.buffer_size = 2048;
  cfg.task_stack = 8192;
  cfg.reconnect_timeout_ms = 2000;
  cfg.network_timeout_ms = 1500;
  auto ws = esp_websocket_client_init(&cfg);
  ESP_ERROR_CHECK(ws ? ESP_OK : ESP_ERR_NO_MEM);
  ESP_ERROR_CHECK(esp_websocket_register_events(ws, WEBSOCKET_EVENT_ANY,
                                                onSocket, nullptr));
  ESP_ERROR_CHECK(esp_websocket_client_start(ws));
  return ws;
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
} // namespace

Calibration loadProfile() {
  Calibration cfg;
  const auto part = esp_partition_find_first(
      ESP_PARTITION_TYPE_DATA, static_cast<esp_partition_subtype_t>(0x40),
      "nook");
  static uint8_t raw[4096];
  if (!part || esp_partition_read(part, 0, raw, sizeof raw) != ESP_OK ||
      memcmp(raw, "NR1A", 4) != 0)
    return cfg;
  uint32_t len, crc;
  memcpy(&len, raw + 4, 4);
  memcpy(&crc, raw + 8, 4);
  if (!len || len > sizeof(raw) - 12 ||
      esp_rom_crc32_le(0, raw + 12, len) != crc)
    return cfg;
  auto doc = parse(reinterpret_cast<char *>(raw + 12), len);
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
void network(void *) {
  auto ws = profile.paired ? start() : nullptr;
  Sample sample;
  char buf[1024];
  Ms last = -1000;
  while (true) {
    if (xQueueReceive(telemetry, &sample, portMAX_DELAY) != pdTRUE)
      continue;
    const int len = encode(buf, sizeof buf, sample);
    if (len <= 0 || size_t(len) >= sizeof buf) {
      stopRequested = true;
      continue;
    }
    if (sample.status.now - last >= 500) {
      puts(buf);
      last = sample.status.now;
    }
    if (ws && linked &&
        esp_websocket_client_send_text(ws, buf, len, pdMS_TO_TICKS(30)) != len)
      stopRequested = true;
  }
}
} // namespace nook
