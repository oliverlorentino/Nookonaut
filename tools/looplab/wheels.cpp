// Native adapter for the unmodified ESP32 control loop. One line = 10 ms.
// Inputs are the same JSON messages decoded on the board. No GPIO or radio.
#include "codec.hpp"
#include <cmath>
#include <iostream>

int main(int argc, char **argv) {
  using namespace nook;
  Calibration cal;
  cal.enabled = true;
  cal.track = 120;
  cal.ticks[0] = cal.ticks[1] = 900;
  Control control(cal, 1);
  Sample sample{};
  auto &s = sample.sensors;
  s.online = s.encoderOK = true;
  double ticks[2]{};
  Ms now = 0;
  const std::string fault = argc == 2 ? argv[1] : "";
  std::string line;
  while (std::getline(std::cin, line)) {
    now += 10;
    Command cmd{};
    auto packet = decode(line.data(), int(line.size()), cmd);
    if (packet == Packet::Reject && line != "{}") return 2;
    for (int i = 0; i < 2; ++i) {
      // Approximate steady speed proportional to PWM. Synthetic quadrature
      // counts are rounded only after accumulation.
      if (fault != "stall") {
        ticks[i] += control.status().duty[i] / 1.1 * 10 * cal.ticks[i] /
                    (cal.diameter[i] * 3.14159265);
      }
      s.count[i] = std::llround(ticks[i]);
    }
    for (auto &t : s.at) t = now;
    for (auto &d : s.mm) d = 900;
    if (control.status().distance >= .035) {
      if (fault == "obstacle") s.mm[1] = 170;
      if (fault == "bumper") s.bumped[0] = true;
    }
    control.tick(now, s, packet == Packet::Stop, false,
                 packet == Packet::Velocity ? &cmd : nullptr);
    sample.status = control.status();
    char buf[1024];
    int n = encode(buf, sizeof buf, sample);
    if (n <= 0 || n >= int(sizeof buf)) return 3;
    std::cout << buf << std::endl;
  }
}
