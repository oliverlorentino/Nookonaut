#include "Wire.h"
TwoWire Wire;
void TwoWire::init() {
  i2c_master_bus_config_t busCfg{};
  busCfg.i2c_port = I2C_NUM_0;
  busCfg.sda_io_num = GPIO_NUM_8;
  busCfg.scl_io_num = GPIO_NUM_9;
  busCfg.clk_source = I2C_CLK_SRC_DEFAULT;
  busCfg.glitch_ignore_cnt = 7;
  i2c_master_bus_handle_t bus;
  ESP_ERROR_CHECK(i2c_new_master_bus(&busCfg, &bus));
  for (int i = 0; i < 4; i++) {
    i2c_device_config_t cfg{};
    cfg.dev_addr_length = I2C_ADDR_BIT_LEN_7;
    cfg.device_address = i ? 0x2f + i : 0x29;
    cfg.scl_speed_hz = 100000;
    ESP_ERROR_CHECK(i2c_master_bus_add_device(bus, &cfg, &devices[i]));
  }
}
void TwoWire::beginTransmission(uint8_t addr) {
  current = addr == 0x29 ? devices[0]
                         : (addr >= 0x30 && addr <= 0x32 ? devices[addr - 0x2f]
                                                         : nullptr);
  pos = n = 0;
  if (!current)
    failed = true;
}
void TwoWire::write(uint8_t value) {
  if (n < sizeof buf)
    buf[n++] = value;
  else
    failed = true;
}
uint8_t TwoWire::endTransmission() {
  if (!failed && i2c_master_transmit(current, buf, n, 15) != ESP_OK)
    failed = true;
  return failed ? 4 : 0;
}
void TwoWire::requestFrom(uint8_t addr, uint8_t len) {
  beginTransmission(addr);
  if (failed || len > sizeof buf ||
      i2c_master_receive(current, buf, len, 15) != ESP_OK)
    failed = true;
  else
    n = len;
}
int TwoWire::read() {
  if (failed || pos >= n) {
    failed = true;
    return 0;
  }
  return buf[pos++];
}
