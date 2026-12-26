#pragma once
// Minimal time API required by Pololu VL53L0X.
#include "esp_timer.h"
#include <stdint.h>
using boolean = bool;
inline uint32_t millis() { return esp_timer_get_time() / 1000; }
