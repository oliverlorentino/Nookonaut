#pragma once
#include "control.hpp"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include <atomic>
namespace nook {
struct Sample {
  Status status;
  Sensors sensors;
};
inline Ms clockMs() { return esp_timer_get_time() / 1000; }
inline QueueHandle_t commands, telemetry;
inline std::atomic<bool> stopRequested{false}, linked{false};
Calibration loadProfile();
void network(void *);
} // namespace nook
