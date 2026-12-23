#include "device.hpp"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_netif.h"
#include "esp_partition.h"
#include "esp_rom_crc.h"
#include "esp_websocket_client.h"
#include "esp_wifi.h"
#include "nvs_flash.h"
#include <cstdio>
#include <cstring>
#include <string>

namespace nook {
namespace {
Profile profile;
void receive(const char *data, int size) {
  Command c;
  switch (decode(data, size, c)) {
  case Packet::Stop:
    stopRequested = true;
    break;
  case Packet::Velocity:
    xQueueOverwrite(commands, &c);
    break;
  case Packet::Reject:
    break;
  }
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

} // namespace

Calibration loadProfile() {
  Calibration cfg;
  const auto part = esp_partition_find_first(
      ESP_PARTITION_TYPE_DATA, static_cast<esp_partition_subtype_t>(0x40),
      "nook");
  static uint8_t raw[4096];
  if (!part || esp_partition_read(part, 0, raw, sizeof raw) != ESP_OK)
    return cfg;
  return unpack(raw, esp_rom_crc32_le, profile);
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
