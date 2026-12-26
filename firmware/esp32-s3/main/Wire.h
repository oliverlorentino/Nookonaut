#pragma once
#include "driver/i2c_master.h"
#include <stdint.h>

// Single-owner adapter for Pololu's register transactions. Sticky errors
// invalidate the complete sample, even if a later transaction succeeds.
class TwoWire {
  i2c_master_dev_handle_t devices[4] = {}, current = nullptr;
  uint8_t buf[32] = {};
  size_t pos = 0, n = 0;

public:
  bool failed = false;
  void init();
  void beginTransmission(uint8_t address);
  void write(uint8_t value);
  uint8_t endTransmission();
  void requestFrom(uint8_t address, uint8_t len);
  int read();
};
extern TwoWire Wire;
