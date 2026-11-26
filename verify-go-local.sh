#!/bin/bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
compose=(docker compose -p owntracks-go -f compose.go.yml)
base=http://127.0.0.1:18083
web=http://127.0.0.1:18080
sim=${1:-booted}
source_app=${IOS_APP:-"$HOME/Developer/oss/owntracks/ios/.build/local/DerivedData/Build/Products/Debug-iphonesimulator/OwnTracks.app"}
mkdir -p .local-checks
work=$(mktemp -d "$PWD/.local-checks/ios.XXXXXXXX")
trap 'rm -r -- "$work"' EXIT
"${compose[@]}" up -d --wait --wait-timeout 45
umask 077
token_file=.local-checks/ios-test.token
if [[ ! -s "$token_file" ]]; then
  "${compose[@]}" exec -T server recorder user create ios-test > "$work/token"
  mv "$work/token" "$token_file"
fi
export RECORDER_TOKEN=$(<"$token_file")
app="$work/OwnTracks.app"
ditto "$source_app" "$app"
buddy=/usr/libexec/PlistBuddy
original=$($buddy -c 'Print CFBundleIdentifier' "$app/Info.plist")
bundle="$original.LocalHTTP"
$buddy -c "Set CFBundleIdentifier $bundle" "$app/Info.plist"
for ext in "$app"/PlugIns/*.appex; do
  id=$($buddy -c 'Print CFBundleIdentifier' "$ext/Info.plist")
  $buddy -c "Set CFBundleIdentifier $bundle${id#"$original"}" "$ext/Info.plist"
done
# The stock app reads both modes’ fallback settings from MQTT.plist.
if $buddy -c 'Print mode' "$app/MQTT.plist" >/dev/null 2>&1; then
  $buddy -c 'Set mode 3' "$app/MQTT.plist"
else
  $buddy -c 'Add mode integer 3' "$app/MQTT.plist"
fi
$buddy -c 'Delete url_preference' "$app/MQTT.plist" 2>/dev/null || true
$buddy -c 'Add url_preference string http://127.0.0.1:18083/pub' \
  -c 'Set auth_preference true' -c 'Set user_preference ios-test' \
  -c "Set pass_preference $RECORDER_TOKEN" -c 'Set deviceid_preference ios-http' \
  -c 'Set trackerid_preference IH' -c 'Set monitoring_preference 2' "$app/MQTT.plist"
# Cleartext is only needed for the disposable loopback simulator artifact.
$buddy -c 'Set NSAppTransportSecurity:NSAllowsArbitraryLoads true' "$app/Info.plist"

req() { curl -fsS --max-time 5 -u "ios-test:$RECORDER_TOKEN" "$@"; }
last() { req "$web/api/0/last?user=ios-test&device=ios-http"; }
xcrun simctl terminate "$sim" "$bundle" >/dev/null 2>&1 || true
xcrun simctl install "$sim" "$app"
xcrun simctl privacy "$sim" grant location-always "$bundle"
xcrun simctl launch --terminate-running-process "$sim" "$bundle" -noMap 1 -noRevgeo 1
sleep 3
lat=37.3349 lon=-122.009
previous=$(last)
if jq -e --argjson lat "$lat" 'any(.[]; ((.lat - $lat) | fabs) < 0.000001)' <<<"$previous" >/dev/null; then lat=37.342; fi
started=$(date +%s)
previous_tst=$(jq -r '.[0].tst // 0' <<<"$previous")
xcrun simctl location "$sim" set "$lat,$lon"
result=''
for ((attempt = 0; attempt < 30; attempt++)); do
  if result=$(last | jq -ec --argjson lat "$lat" --argjson lon "$lon" --argjson started "$started" \
    --argjson previous "$previous_tst" '.[] | select(((.lat - $lat) | fabs) < 0.000001 and
      ((.lon - $lon) | fabs) < 0.000001 and .tst > $previous and .tst >= ($started - 2))'); then break; fi
  sleep 1
done
if [[ -z "$result" ]]; then
  echo 'No fresh iOS HTTP location arrived' >&2
  exit 1
fi
tst=$(jq -r .tst <<<"$result")
point=$(jq -c '{_type,lat,lon,tst}' <<<"$result")
for _ in 1 2; do
  [[ $(req -H 'Content-Type: application/json' -d "$point" "$base/pub?u=ios-test&d=ios-http") == '[]' ]]
done
count=$("${compose[@]}" exec -T db psql -U owntracks -d owntracks -Atc \
  "SELECT count(*) FROM locations l JOIN devices d ON d.id=l.device_id JOIN users u ON u.id=d.user_id WHERE u.username='ios-test' AND d.name='ios-http' AND tst=$tst AND lat=$lat AND lon=$lon")
[[ "$count" == 1 ]]
node ./verify-web.mjs "$web" "$work"
printf 'Verified iOS HTTP → Go → PostgreSQL → frontend marker; replay did not duplicate the point.\n'
