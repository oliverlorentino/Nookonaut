// Native sensor socket for the unchanged R1 firmware logic. One exchange per 10 ms.
#include "codec.hpp"
#include <memory>
#include <cstring>
using namespace nook;
static std::unique_ptr<Control> control;
static Sample sample;
extern "C" int setup(float track, float diameter, int ticks, int clearance) {
  Calibration cal;
  cal.enabled = true;
  cal.track = track;
  cal.diameter[0] = cal.diameter[1] = diameter;
  cal.ticks[0] = cal.ticks[1] = ticks;
  cal.clearance = clearance;
  if (!cal.valid()) return 0;
  control.reset(new Control(cal, 1));
  sample = {};
  return 1;
}
extern "C" const char* tick(int now, int l, int r, int a, int b, int c, int bump, int measured, const char* msg){
  auto &s=sample.sensors;
  s.online=s.encoderOK=true;
  s.count[0]=l; s.count[1]=r;
  s.mm[0]=a; s.mm[1]=b; s.mm[2]=c;
  s.bumped[0]=bump&1; s.bumped[1]=bump&2;
  for(auto &t:s.at)t=measured;
  Command cmd{};
  auto kind=decode(msg, std::strlen(msg),cmd);
  control->tick(now,s,kind==Packet::Stop,false,kind==Packet::Velocity?&cmd:nullptr);
  sample.status=control->status();
  static char buf[1024];
  int n=encode(buf,sizeof buf,sample);
  return n>0 && n<int(sizeof buf)?buf:nullptr;
}
