#include "VL53L0X.h"
#include "device.hpp"
#include "driver/gpio.h"
#include "driver/ledc.h"
#include "driver/pulse_cnt.h"
#include "esp_log.h"
#include "esp_random.h"
#include "esp_task_wdt.h"
#include <cmath>

namespace nook {
namespace {
constexpr gpio_num_t enable = GPIO_NUM_17;
constexpr gpio_num_t in1[] = {GPIO_NUM_4, GPIO_NUM_6},
                     in2[] = {GPIO_NUM_5, GPIO_NUM_7};
constexpr int pwm[] = {15, 16};
constexpr int encA[] = {13, 18}, encB[] = {14, 21};
constexpr gpio_num_t bump[] = {GPIO_NUM_38, GPIO_NUM_39};
constexpr gpio_num_t shut[] = {GPIO_NUM_10, GPIO_NUM_11, GPIO_NUM_12};
constexpr ledc_mode_t speedMode = LEDC_LOW_SPEED_MODE;
pcnt_unit_handle_t enc[2];
Calibration cal;
struct Ranges {
  int mm[3] = {};
  Ms at[3] = {};
};
QueueHandle_t ranges;
std::atomic<unsigned> contact{0};
std::atomic<bool> overdue{false};
std::atomic<uint32_t> fed{0};
void cut() { gpio_set_level(enable, 0); }
void bumperISR(void *arg) {
  cut();
  contact.fetch_or(1u << reinterpret_cast<uintptr_t>(arg));
}
// Independent of I2C, transport and control. If a tick is missed, cut
// STBY without waiting for the task watchdog to reboot the whole chip.
void deadman(void *) {
  if (uint32_t(clockMs()) - fed.load() > 40) {
    cut();
    overdue = true;
  }
}
void output(gpio_num_t pin) {
  ESP_ERROR_CHECK(gpio_set_level(pin, 0));
  gpio_config_t out{};
  out.pin_bit_mask = 1ULL << pin;
  out.mode = GPIO_MODE_OUTPUT;
  ESP_ERROR_CHECK(gpio_config(&out));
}
void drive(const Status &q) {
  if (q.mode != Mode::Moving)
    cut();
  for (int i = 0; i < 2; i++) {
    float d = q.duty[i];
    ESP_ERROR_CHECK(gpio_set_level(in1[i], d > 0));
    ESP_ERROR_CHECK(gpio_set_level(in2[i], d < 0));
    const auto ch = static_cast<ledc_channel_t>(i);
    ESP_ERROR_CHECK(ledc_set_duty(speedMode, ch,
                                  static_cast<unsigned>(std::abs(d) * 1023)));
    ESP_ERROR_CHECK(ledc_update_duty(speedMode, ch));
  }
  if (q.mode == Mode::Moving) {
    gpio_set_level(enable, 1);
    // Handle an interrupt racing the output write.
    if (contact.load() || stopRequested.load() || overdue.load() ||
        !linked.load())
      cut();
  }
}
void initMotor() {
  ledc_timer_config_t timer{};
  timer.speed_mode = speedMode;
  timer.duty_resolution = LEDC_TIMER_10_BIT;
  timer.freq_hz = 20000;
  timer.clk_cfg = LEDC_AUTO_CLK;
  ESP_ERROR_CHECK(ledc_timer_config(&timer));
  ESP_ERROR_CHECK(gpio_install_isr_service(0));
  for (int i = 0; i < 2; i++) {
    output(in1[i]);
    output(in2[i]);
    ledc_channel_config_t ch{};
    ch.gpio_num = pwm[i];
    ch.speed_mode = speedMode;
    ch.channel = static_cast<ledc_channel_t>(i);
    ESP_ERROR_CHECK(ledc_channel_config(&ch));
    pcnt_unit_config_t unit{};
    unit.low_limit = -30000;
    unit.high_limit = 30000;
    unit.flags.accum_count = 1;
    ESP_ERROR_CHECK(pcnt_new_unit(&unit, &enc[i]));
    pcnt_glitch_filter_config_t filter{};
    filter.max_glitch_ns = 1000;
    ESP_ERROR_CHECK(pcnt_unit_set_glitch_filter(enc[i], &filter));
    for (int b = 0; b < 2; b++) {
      pcnt_chan_config_t pins{};
      pins.edge_gpio_num = b ? encB[i] : encA[i];
      pins.level_gpio_num = b ? encA[i] : encB[i];
      pcnt_channel_handle_t c;
      ESP_ERROR_CHECK(pcnt_new_channel(enc[i], &pins, &c));
      ESP_ERROR_CHECK(
          pcnt_channel_set_edge_action(c,
                                       b ? PCNT_CHANNEL_EDGE_ACTION_DECREASE
                                         : PCNT_CHANNEL_EDGE_ACTION_INCREASE,
                                       b ? PCNT_CHANNEL_EDGE_ACTION_INCREASE
                                         : PCNT_CHANNEL_EDGE_ACTION_DECREASE));
      ESP_ERROR_CHECK(
          pcnt_channel_set_level_action(c, PCNT_CHANNEL_LEVEL_ACTION_INVERSE,
                                        PCNT_CHANNEL_LEVEL_ACTION_KEEP));
    }
    ESP_ERROR_CHECK(pcnt_unit_add_watch_point(enc[i], -30000));
    ESP_ERROR_CHECK(pcnt_unit_add_watch_point(enc[i], 30000));
    ESP_ERROR_CHECK(pcnt_unit_enable(enc[i]));
    ESP_ERROR_CHECK(pcnt_unit_clear_count(enc[i]));
    ESP_ERROR_CHECK(pcnt_unit_start(enc[i]));
    gpio_config_t sw{};
    sw.pin_bit_mask = 1ULL << bump[i];
    sw.mode = GPIO_MODE_INPUT;
    sw.intr_type = cal.pressedLow ? GPIO_INTR_NEGEDGE : GPIO_INTR_POSEDGE;
    ESP_ERROR_CHECK(gpio_config(&sw));
    ESP_ERROR_CHECK(gpio_isr_handler_add(
        bump[i], bumperISR, reinterpret_cast<void *>(uintptr_t(i))));
  }
  gpio_config_t key{};
  key.mode = GPIO_MODE_INPUT;
  key.pull_up_en = GPIO_PULLUP_ENABLE;
  key.pin_bit_mask = 1;
  ESP_ERROR_CHECK(gpio_config(&key));
}

bool initSensors(VL53L0X *sensors) {
  for (auto pin : shut) {
    gpio_set_level(pin, 0);
    gpio_config_t cfg{};
    cfg.pin_bit_mask = 1ULL << pin;
    cfg.mode = GPIO_MODE_OUTPUT_OD;
    ESP_ERROR_CHECK(gpio_config(&cfg));
  }
  vTaskDelay(pdMS_TO_TICKS(10));
  Wire.failed = false;
  for (int i = 0; i < 3; i++) {
    gpio_set_level(shut[i], 1); // high impedance, module pulls XSHUT up
    vTaskDelay(pdMS_TO_TICKS(10));
    auto &tof = sensors[i];
    tof = VL53L0X();
    tof.setTimeout(80);
    if (!tof.init() || Wire.failed)
      return false;
    tof.setAddress(0x30 + i);
    if (tof.readReg(VL53L0X::IDENTIFICATION_MODEL_ID) != 0xee || Wire.failed)
      return false;
  }
  for (int i = 0; i < 3; i++)
    sensors[i].startContinuous(60);
  return !Wire.failed;
}
void rangeTask(void *) {
  Wire.init();
  VL53L0X sensor[3];
  for (;;) {
    Ranges r{};
    xQueueOverwrite(ranges, &r);
    if (!initSensors(sensor)) {
      ESP_LOGW("ToF", "initialization failed");
      vTaskDelay(1000);
      continue;
    }
    Ms began = clockMs();
    while (!Wire.failed) {
      for (int i = 0; i < 3; i++) {
        auto &tof = sensor[i];
        if (tof.readReg(VL53L0X::RESULT_INTERRUPT_STATUS) & 7) {
          uint8_t data[12] = {};
          tof.readMulti(VL53L0X::RESULT_RANGE_STATUS, data, sizeof data);
          tof.writeReg(VL53L0X::SYSTEM_INTERRUPT_CLEAR, 1);
          // Raw device status 11 = range complete. Never turn an error into
          // free space.
          r.mm[i] = !Wire.failed && ((data[0] >> 3) & 15) == 11
                        ? (data[10] << 8) | data[11]
                        : 0;
          r.at[i] = clockMs();
        }
        if (clockMs() - (r.at[i] ? r.at[i] : began) > 400)
          Wire.failed = true;
      }
      if (!Wire.failed)
        xQueueOverwrite(ranges, &r);
      vTaskDelay(pdMS_TO_TICKS(8));
    }
  }
}
void controlTask(void *) {
  uint32_t boot = esp_random();
  Control control(cal, boot ? boot : 1);
  ESP_ERROR_CHECK(esp_task_wdt_add(nullptr));
  esp_timer_create_args_t args{};
  args.callback = deadman;
  args.name = "STBY";
  esp_timer_handle_t timer;
  ESP_ERROR_CHECK(esp_timer_create(&args, &timer));
  fed = clockMs();
  ESP_ERROR_CHECK(esp_timer_start_periodic(timer, 10000));
  TickType_t tick = xTaskGetTickCount();
  Ms pressedAt = -1;
  bool released = false;
  Ranges r{};
  Sample sample{};
  int n = 0;
  for (;;) {
    Sensors &s = sample.sensors;
    xQueuePeek(ranges, &r, 0);
    for (int i = 0; i < 3; i++) {
      s.mm[i] = r.mm[i];
      s.at[i] = r.at[i];
    }
    unsigned hit = contact.exchange(0);
    s.encoderOK = true;
    for (int i = 0; i < 2; i++) {
      int v = 0;
      if (pcnt_unit_get_count(enc[i], &v) != ESP_OK)
        s.encoderOK = false;
      s.count[i] = v;
      s.bumped[i] =
          (hit & (1u << i)) || (gpio_get_level(bump[i]) == !cal.pressedLow);
    }
    const Ms now = clockMs();
    bool reset = false;
    if (gpio_get_level(GPIO_NUM_0)) {
      released = true;
      pressedAt = -1;
    } else if (released) {
      if (pressedAt < 0)
        pressedAt = now;
      if (now - pressedAt >= 1000) {
        reset = true;
        released = false;
      }
    }
    s.online = linked.load();
    s.late = overdue.exchange(false);
    Command c;
    const bool got = xQueueReceive(commands, &c, 0) == pdTRUE;
    const bool stop = stopRequested.exchange(false);
    control.tick(now, s, stop, reset, got ? &c : nullptr);
    sample.status = control.status();
    drive(sample.status);
    fed = now;
    if (++n == 5) {
      xQueueOverwrite(telemetry, &sample);
      n = 0;
    }
    ESP_ERROR_CHECK(esp_task_wdt_reset());
    vTaskDelayUntil(&tick, pdMS_TO_TICKS(10));
  }
}
} // namespace
} // namespace nook
extern "C" void app_main() {
  using namespace nook;
  output(enable);
  cal = loadProfile();
  initMotor();
  commands = xQueueCreate(1, sizeof(Command));
  ranges = xQueueCreate(1, sizeof(Ranges));
  telemetry = xQueueCreate(1, sizeof(Sample));
  ESP_ERROR_CHECK(commands && ranges && telemetry ? ESP_OK : ESP_ERR_NO_MEM);
  ESP_ERROR_CHECK(xTaskCreatePinnedToCore(controlTask, "wheel", 6144, nullptr,
                                          20, nullptr, 1) == pdPASS
                      ? ESP_OK
                      : ESP_ERR_NO_MEM);
  ESP_ERROR_CHECK(xTaskCreate(rangeTask, "tof", 6144, nullptr, 5, nullptr) ==
                          pdPASS
                      ? ESP_OK
                      : ESP_ERR_NO_MEM);
  ESP_ERROR_CHECK(xTaskCreate(network, "link", 8192, nullptr, 4, nullptr) ==
                          pdPASS
                      ? ESP_OK
                      : ESP_ERR_NO_MEM);
}
