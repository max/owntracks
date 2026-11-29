# Where an OwnTracks iOS location report comes from

**Scope:** the stock OwnTracks iOS **27.1.2** `_type: "location"` message, sent over HTTP, and the Go Recorder in this repository. This is not the Android schema or a dictionary of every OwnTracks message type. Fields in a `transition`, `status`, `waypoint`, or encrypted envelope are a different contract. Unknown client extensions can also appear; they do not acquire a known source just because the Recorder stores them.

## Who classifies motion?

**Apple’s Core Motion framework supplies the classification on the phone. Neither OwnTracks nor the Recorder infers walking or driving from the track.** OwnTracks checks activity availability and authorization, subscribes with `CMMotionActivityManager.startActivityUpdatesToQueue`, and keeps the latest `CMMotionActivity` object. When building a location report, it checks six Boolean properties and adds the name of every true one to `motionactivities`: `stationary`, `walking`, `running`, `automotive`, `cycling`, `unknown`.

Three consequences for interpreting the data:

- It’s an **array**, not a mutually exclusive category. Don’t collapse it to a single enum. `automotive` is a classification of device motion; it does not establish who was driving.
- An explicit `["unknown"]` is different from **no field**. The app omits the field if there is no usable activity, no flag is set, or extended reporting is off. Absence does not mean stationary.
- The activity callback is independent of the Core Location callback. OwnTracks does **not** serialize the activity’s `startDate`, classifier confidence, raw accelerometer samples, or a model version. You cannot reconstruct a probability or prove the label applied at exactly `tst`. Apple owns the classifier implementation; the client source shows the labels it consumes, not the model or its sensor weights.

This illustrates how the whole report works: it is **one location fix plus a snapshot of several other sources**. It is not a synchronized sensor reading. Authentication identifies the publishing account; it doesn’t attest that the hardware measured any particular field.

## Location fix and clocks

| Field | Producer and transformation | Interpretation |
|---|---|---|
| `_type` | OwnTracks writes the literal string `location` in `waypointAsJSON:`. | Wire protocol discriminator, not sensor data. |
| `lat` | `CLLocation.coordinate.latitude` → waypoint → six decimal places. | Latitude in degrees. Core Location supplies the estimate; the payload does not identify the underlying positioning source. |
| `lon` | `CLLocation.coordinate.longitude`, same serialization as latitude. | Longitude in degrees. Decimal precision is not positional accuracy. |
| `tst` | `CLLocation.timestamp` converted to Unix seconds, zero decimal places. | **Time of the fix** on the device. Not upload time and not necessarily unique. |
| `created_at` | OwnTracks compares the fix timestamp with the phone’s current time when building the waypoint. Normally it uses the fix time; when they differ by more than one second it uses the current time. The serializer emits the field only if the difference is greater than one second. | Time the app created the report, when meaningfully different from `tst`. Not an HTTP retry timestamp. |
| `acc` | `CLLocation.horizontalAccuracy`, emitted to whole meters if nonnegative. | Estimated horizontal uncertainty; not the actual distance from ground truth. Independent of the extended-data toggle. |
| `alt` | `CLLocation.altitude`, serialized to whole meters with extended reporting. | Core Location altitude, **not** a pressure-to-altitude calculation by OwnTracks. The serializer does not require a valid `vac` before sending `alt`. |
| `vac` | `CLLocation.verticalAccuracy`, whole meters, only if nonnegative and extended data is enabled. | Estimated vertical uncertainty. An absent value is not zero error. |
| `vel` | `CLLocation.speed` in m/s → app multiplies valid speeds by 3.6 → whole km/h. Extended data; negative values omitted. | Estimated speed at this fix, not speed computed by the server between uploads. Zero is a valid value. |
| `cog` | `CLLocation.course`, whole degrees, nonnegative only, extended data. | Direction of travel relative to true north; **not** the direction the phone is facing. |

Core Location can supply a recent cached fix, and simulator-injected fixes go through the same serializer. A visit is a useful subtlety: in `didVisit:`, the app reports `manager.location` if available, not the `CLVisit` arrival/departure times and coordinates as separate fields. The trigger describes *why* it reported; it does not change the definition of `tst`.

## Device, environment, and app state

| Field | Producer and transformation | Interpretation |
|---|---|---|
| `p` | Apple Core Motion `CMAltimeter` supplies `CMAltitudeData.pressure`; OwnTracks takes the most recent available value and emits three decimals. Extended data. | Atmospheric pressure in **kPa**, not hPa, relative altitude, or a weather-service estimate. Sensor availability/permission matters. |
| `motionactivities` | Core Motion classifies; OwnTracks maps the latest activity flags to strings. Extended data. | Device activity labels; see above. No confidence or classification time on the wire. |
| `m` | OwnTracks reads its own `LocationManager.monitoring` enum when building the report. Extended data. | **App monitoring mode**: `-1` quiet, `0` manual, `1` significant, `2` move. `m: 2` does not mean the phone was moving. |
| `t` | OwnTracks passes a trigger code from the call site that requested publication. | Examples: `u` send-now, `r` report-location request, `t` timer, `v` visit callback, `p` refresh path, `b` beacon region, `c` circular region. Case matters (`C` is also used). A normal location callback can omit `t`. Not a timestamp. |
| `batt` | UIKit `UIDevice.currentDevice.batteryLevel` → fraction × 100 → integer percent; omitted when unavailable. | Battery sample at report construction, not at server receipt. |
| `bs` | UIKit `UIDevice.currentDevice.batteryState` numeric enum. OwnTracks omits the unknown state. | `1` unplugged, `2` charging, `3` full. Not inferred from consecutive `batt` values. |
| `conn` | OwnTracks’ `ConnType` monitors Apple Network framework paths and interfaces, then the report builder encodes its current classification. Extended data. | `w` Wi-Fi, `m` mobile, `o` no connection; unknown omitted. This does **not** tell you which network later delivered a queued report. |
| `ssid` | On the Wi-Fi path the app reads the network name obtained via `NEHotspotNetwork.fetchCurrent`. Extended data; nonempty only. | Wi-Fi network name as exposed by iOS. Unavailable details may be omitted even when `conn` is `w`. |
| `bssid` | Same Wi-Fi API, access-point identifier. Extended data; nonempty only. | Identifies the access point, not the iPhone. Potentially identifying even without coordinates. |

## Identity, regions, and annotations

| Field | Producer and transformation | Interpretation |
|---|---|---|
| `tid` | OwnTracks takes the configured tracker ID. If empty, its effective-ID logic uses the uppercased last two characters of the device component (or the whole component if shorter). | A short display label. It can collide or change; don’t use it as a primary key or credential. |
| `inregions` | OwnTracks iterates the tracked friend’s configured regions, excludes follow regions, and looks up its maintained inside-state for circular and beacon regions. Emits the matching **names**. | Client-reported membership, not a Postgres point-in-polygon result. An empty array means the app listed none. |
| `inrids` | In the same loop, OwnTracks calls `getAndFillRid` for each matching region. | The IDs corresponding to those names. Not Apple beacon hardware identifiers and not IDs assigned by the Recorder. |
| `poi` | The report caller can pass a POI string, e.g. through `sendNow:withPOI:…`. OwnTracks copies it if nonempty. | Annotation. Not a reverse-geocoded place chosen by Apple Maps or the server. |
| `tag` | OwnTracks reads the app’s current `tag` from `NSUserDefaults` and copies it if nonempty. | App/user-defined context, not a sensor classification. |
| `image` | Optional image bytes passed to the report builder; OwnTracks base64-encodes them. | Attachment content, not evidence of when or where it was captured. It can dominate report size. The Go service defaults to 64 KiB for the entire request body, including the base64 image and the rest of the JSON. Set `RECORDER_BODY_LIMIT_BYTES` to override this limit in bytes. The local Go Compose stack sets it to 64 MiB by default. |
| `imagename` | Optional name passed alongside the attachment and copied if present. | Caller-supplied metadata; not a trusted filename. |
| `topic` | The iOS HTTP sender adds its topic to the JSON before queueing it. | Logical OwnTracks topic even though the transport is HTTP. On `/last`, Go constructs its own canonical topic rather than trusting this client string. |

`X-Limit-U` and `X-Limit-D` are **HTTP headers, not sensor or JSON fields**. iOS sends its configured user/device and can send Basic Auth separately. In the Go service, the authenticated account determines the stored username; a conflicting publish user is rejected. The device name is a client selection, not a hardware identifier. A shared account is therefore not proof of an individual phone’s identity.

## What our Go Recorder and PostgreSQL add

| Field | Actual source | Important distinction |
|---|---|---|
| `_http` | Go sets `true` on accepted HTTP location reports. | Describes transport, not connectivity at the time of the fix. |
| `ghash` | Go calculates a seven-character geohash from submitted `lat` and `lon`. | A spatial encoding of the same client claim, not independent corroboration. |
| `isotst` | Go formats `tst` as a UTC RFC 3339 string. | Same instant as `tst`; not a fresh clock reading. |
| `disptst` | Go formats `tst` as `YYYY-MM-DD HH:MM:SS` in UTC. | Display string with no explicit offset. Use `tst` for comparisons. |
| `isorcv` | In the current Go implementation this is **also derived from `tst`**. Included in history, stripped from `/last`. | Despite the name, **do not use it to measure receipt time or offline delay**. |
| `username`, `device`, `topic` on `/last` | Go uses stored identity and builds `owntracks/<username>/<device>`. | Server projection for the latest response. History preserves client fields and does not generally add that identity projection. |
| `id` | PostgreSQL identity column when a history row is inserted. `latest.id` references that row. | Internal identifier, not an iOS message ID or chronological fix order. |
| `received_at` | PostgreSQL `clock_timestamp()` at insert. | Actual database-side insert time, not commit time. A deduplicated retry doesn’t create a new receipt record. Not currently returned as a standard location field. |

**Offline example:** iOS provides a fix timestamped 10:00:00. OwnTracks builds the report at 10:00:05 while offline and uploads it at 11:00. `tst` represents 10:00:00; `created_at` represents 10:00:05; `conn` may still say `o`; `received_at` is around 11:00. `isorcv` will say 10:00:00, **not** 11:00. `received_at - tst` is an estimate of total age at ingest, not an exact network transit time: it includes queue delay and differences between phone and server clocks.

## Storage implications

- **Native columns:** identity, `tst`, `lat`, `lon`, and `received_at` have concrete uses in keys, time ranges, coordinate queries, ordering, and lag diagnostics. `t`, `tid`, and `tst` are three different fields: trigger, display label, and fix time.
- **Document fields:** preserve optional sensor values, arrays, annotations, and unknown extensions. Don’t substitute zero for missing accuracy or speed, `false` for missing region state, or `stationary` for missing motion. Avoid assigning a classifier confidence that never arrived.
- **Retention and logging:** raw tracks, SSID/BSSID, named regions, tags, and photographs can identify people and places. They need not appear in request logs or performance fixtures. Store full reports only where that fidelity is intended.
- **Implemented storage:** migration 007 replaces historical JSONB plus generated wire text with a text history document and one pre-rendered latest document per device. See the [storage dictionary and no-tenant benchmark](recorder-storage.md).

## Primary sources

OwnTracks links are pinned to the exact iOS commit examined (`bbb7b762`, release `27.1.2`). The Go links refer to this checkout.

- [iOS report assembly, battery, regions, networking and motion flags](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/OwnTracksAppDelegate.m#L1546-L1657)
- [Core Location → waypoint conversion and speed units](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/coredata/Friend%2BCoreDataClass.m#L303-L351)
- [Exact wire keys, rounding and omission rules](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/OwnTracking.m#L554-L661)
- [Core Motion subscriptions](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/LocationManager.m#L249-L283) and [Apple’s CMMotionActivity API](https://developer.apple.com/documentation/coremotion/cmmotionactivity)
- [Network path classification and Wi-Fi details](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/ConnType.m#L32-L156)
- [HTTP queue construction and request headers](https://github.com/owntracks/ios/blob/bbb7b76220ff5e62b46ddaf76ac47b72cfd21c95/OwnTracks/OwnTracks/Connection.m#L339-L461)
- [Go publish](../recorder/internal/recorder/publish.go), [Go read projections](../recorder/internal/recorder/reads.go) and [PostgreSQL migrations](../recorder/migrations/)
