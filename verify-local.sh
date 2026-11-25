#!/bin/bash
set -euo pipefail
cd -- "$(dirname -- "$0")"

simulator=${1:-booted}
app=${IOS_APP:-"$HOME/Developer/oss/owntracks/ios/.build/local/DerivedData/Build/Products/Debug-iphonesimulator/OwnTracks.app"}
base=http://127.0.0.1:8080
bundle=$(/usr/libexec/PlistBuddy -c 'Print CFBundleIdentifier' "$app/Info.plist")

# Configure the simulator build artifact only; leave the upstream checkout untouched.
/usr/libexec/PlistBuddy \
  -c 'Set host_preference 127.0.0.1' \
  -c 'Set port_preference 1883' \
  -c 'Set tls_preference false' \
  -c 'Set user_preference owntracks' \
  -c 'Set pass_preference owntracks' \
  -c 'Set deviceid_preference ios-simulator' \
  -c 'Set trackerid_preference IS' \
  -c 'Set monitoring_preference 2' "$app/MQTT.plist"

docker compose up -d --wait --wait-timeout 30
curl -fsS --max-time 3 -o /dev/null "$base/"
last() { curl -fsS --max-time 3 "$base/api/0/last"; }
report='if type == "array" then .[] | select(.topic == "owntracks/owntracks/ios-simulator") else empty end'

xcrun simctl install "$simulator" "$app"
xcrun simctl privacy "$simulator" grant location-always "$bundle"
xcrun simctl launch --terminate-running-process "$simulator" "$bundle" -noMap 1 -noRevgeo 1
# Let the app start its location manager before injecting the test point.
sleep 3

# Alternate points far enough apart to trigger movement reporting on every run.
lat=37.3349 lon=-122.009
if last | jq -e --argjson lat "$lat" "$report | select(.lat == \$lat)" >/dev/null; then
  lat=37.342 lon=-122.009
fi
started=$(date +%s)
xcrun simctl location "$simulator" set "$lat,$lon"
for ((attempt = 0; attempt < 30; attempt++)); do
  if result=$(last | jq -ec --argjson lat "$lat" --argjson lon "$lon" --argjson started "$started" \
    "$report | select(.lat == \$lat and .lon == \$lon and .tst >= \$started)"); then
    printf 'Verified iOS → MQTT → Recorder → frontend API:\n%s\n' "$result"
    exit 0
  fi
  sleep 1
done
printf 'No fresh simulator location reached %s/api/0/last for %s,%s\n' "$base" "$lat" "$lon" >&2
exit 1
