// Consume a real Go-packed partition, then drive the same codec and control
// code as the board with synthetic readings and a deterministic 10 ms clock.
#include "codec.hpp"
#include <cassert>
#include <iostream>
#include <zlib.h>
using namespace nook;
int main() {
  uint8_t raw[4096];
  std::cin.read(reinterpret_cast<char *>(raw), sizeof raw);
  assert(std::cin);
  auto checksum = [](uint32_t seed, const uint8_t *data,
                     uint32_t n) -> uint32_t { return crc32(seed, data, n); };
  Profile p;
  auto cal = unpack(raw, checksum, p);
  assert(cal.enabled && p.paired && cal.track == 120 && cal.ticks[0] == 600 &&
         cal.ticks[1] == 900 && p.headers.size() == 88);
  raw[123] ^= 1;
  assert(!unpack(raw, checksum, p).enabled && !p.paired);
  Control control(cal, 0xffffffff);
  Sample sample{};
  Sensors &s = sample.sensors;
  s.online = s.encoderOK = true;
  for (int &v : s.mm)
    v = 510;
  Ms now = 0;
  auto step = [&](Packet kind, const Command *cmd) {
    now += 10;
    for (auto &t : s.at)
      t = now;
    control.tick(now, s, kind == Packet::Stop, false,
                 kind == Packet::Velocity ? cmd : nullptr);
  };
  for (int i = 0; i < 30; i++)
    step(Packet::Reject, nullptr);
  std::string line;
  while (std::getline(std::cin, line)) {
    Command cmd;
    auto kind = decode(line.data(), line.size(), cmd);
    step(kind, &cmd);
    sample.status = control.status();
    char buf[1024];
    int n = encode(buf, sizeof buf, sample);
    assert(n > 0 && n < 1024);
    std::cout << buf << std::endl;
  }
}
