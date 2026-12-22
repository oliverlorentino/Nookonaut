#!/bin/bash
set -eu
device=${NOOK_DEVICE:-$(xcrun simctl list devices available -j | python3 -c '
import json, sys
devices=json.load(sys.stdin)["devices"]
print(next(d["udid"] for runtime in sorted(devices, reverse=True)
           if "iOS" in runtime for d in devices[runtime] if d["name"].startswith("iPhone")))
')}
xcrun simctl bootstatus "$device" -b
xcrun simctl install "$device" DerivedData/Build/Products/Debug-iphonesimulator/Nook.app
export NOOK_DEMO_CODE=$(openssl rand -hex 16)
python3 Tools/demo_gateway.py &
gateway=$!
trap 'kill "$gateway" || true' EXIT
export SIMCTL_CHILD_NOOK_SIM_CODE="$NOOK_DEMO_CODE"
app=org.nookonaut.nook01
xcrun simctl launch "$device" "$app"
dir=$(xcrun simctl get_app_container "$device" "$app" data)
for i in {1..90}; do
    if (( i % 10 == 0 )); then
        echo "Last app checkpoint: $(cat "$dir/Documents/simulator-check.txt" || echo unavailable)"
    fi
    if grep -qs PASS "$dir/Documents/simulator-check.txt"; then
        echo "Simulator paired, received speech and confirmed stop"
        exit 0
    fi
    sleep 1
done
echo "Did not receive simulator acknowledgement"
xcrun simctl spawn "$device" launchctl list | grep nookonaut || true
find "$HOME/Library/Logs/DiagnosticReports" -name "Nook*.ips" -print | head -5
exit 1
