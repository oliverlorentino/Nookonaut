package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

// bridge.sh builds the target with the IDF version of cJSON and no hardware.
func TestBoardCodec(t *testing.T) {
	path := os.Getenv("NOOK_R1_BRIDGE")
	if path == "" {
		t.Skip("run firmware/esp32-s3/bridge.sh")
	}
	p := profile(t)
	p.Enabled = true
	p.Track = 120
	p.LT = 600
	p.RT = 900
	blob, err := p.blob()
	if err != nil {
		t.Fatal(err)
	}
	buf := bytes.NewBuffer(blob)
	cmd := velocity{IDs: IDs{Version: 1, Type: "motion.set_velocity", Device: "NOOK-01", Session: 4294967295, Generation: 1, Operation: 1, Lease: 1, Seq: 1}, Issued: 300, TTL: 200, V: .06}
	raw, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{
		"{", string(raw) + "x", string(raw[:len(raw)-1]) + `,"seq":2}`, string(raw), string(raw), `{"type":"motion.stop"}`, string(raw),
	} {
		buf.WriteString(item + "\n")
	}
	process := exec.CommandContext(t.Context(), path)
	process.Stdin = buf
	out, err := process.CombinedOutput()
	if err != nil {
		t.Fatalf("bridge failed %v %s", err, out)
	}
	rows := json.NewDecoder(bytes.NewReader(out))
	for i, state := range []string{"idle", "idle", "idle", "moving", "moving", "stopping", "stopping"} {
		var s status
		if err := rows.Decode(&s); err != nil || !s.valid() || s.State != state || s.Session != cmd.Session || s.Ranges[2] != 510 || s.Time != 310+10*int64(i) {
			t.Fatalf("sample %d: %+v %v", i, s, err)
		}
		if state == "moving" && (s.Seq != 1 || s.Duty[0] <= 0 || s.Duty[1] <= 0) {
			t.Fatal("missing drive")
		}
		if state == "stopping" && (s.Generation != 2 || s.Duty[0] != 0 || s.Stopped) {
			t.Fatal("unsafe stop")
		}
	}
}
