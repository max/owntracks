package recorder

import (
	"encoding/json"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (a app) publish(c fiber.Ctx) error {
	owner := requestOwner(c)
	user, device := field(c, "u"), field(c, "d")
	if user != "" && user != owner.name {
		return fiber.ErrForbidden
	}
	if device == "" {
		device = "phone"
	}
	if !name.MatchString(device) {
		return fiber.ErrBadRequest
	}

	if len(c.Body()) == 0 {
		return jsonBytes(c, []byte("[]"))
	}

	var p struct {
		Type string `json:"_type"`
		Lat  *float64
		Lon  *float64
		Tst  int64
	}
	if err := json.Unmarshal(c.Body(), &p); err != nil {
		return fiber.ErrBadRequest
	}

	if p.Type == "encrypted" {
		// TODO: implement encryption. Return 5xx so iOS keeps the queued report.
		return c.Status(fiber.StatusNotImplemented).SendString("encrypted reports are not supported")
	}
	if p.Type != "location" {
		return jsonBytes(c, []byte("[]"))
	}
	if p.Lat == nil || p.Lon == nil || *p.Lat < -90 || *p.Lat > 90 || *p.Lon < -180 || *p.Lon > 180 || p.Tst <= 0 || p.Tst > 253402300799 {
		return fiber.ErrBadRequest
	}

	t := time.Unix(p.Tst, 0).UTC()
	iso := t.Format(time.RFC3339)

	// Validate known fields above, but preserve client extensions in the stored report.
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(c.Body(), &doc); err != nil {
		return fiber.ErrBadRequest
	}

	set := func(key, value string) { doc[key], _ = json.Marshal(value) }
	doc["_http"] = json.RawMessage("true")
	set("ghash", geohash(*p.Lat, *p.Lon))
	set("isotst", iso)
	set("isorcv", iso)
	set("disptst", t.Format(time.DateTime))
	history, _ := json.Marshal(doc)

	// The latest response carries canonical identity; history keeps the submitted topic.
	delete(doc, "isorcv")
	set("username", owner.name)
	set("device", device)
	set("topic", "owntracks/"+owner.name+"/"+device)
	head, _ := json.Marshal(doc)

	// One commit records the fix and advances the map marker. A replay creates no row;
	// a late fix stays in history but cannot move the marker backwards.
	_, err := a.db.Exec(c.Context(), `WITH point AS (
	 INSERT INTO locations(device_id,tst,lat,lon,history_json) VALUES(recorder_device($1,$2),$3,$4,$5,$6)
	 ON CONFLICT(device_id,tst,lat,lon) DO NOTHING RETURNING device_id,id,tst)
	 INSERT INTO latest(device_id,id,tst,latest_json) SELECT device_id,id,tst,$7 FROM point
	 ON CONFLICT(device_id) DO UPDATE SET id=excluded.id,tst=excluded.tst,latest_json=excluded.latest_json
	 WHERE latest.tst<excluded.tst`, owner.id, device, p.Tst, *p.Lat, *p.Lon, string(history), string(head))
	if err != nil {
		return dbFailure(err)
	}
	return jsonBytes(c, []byte("[]"))
}

func geohash(lat, lon float64) string {
	const alphabet = "0123456789bcdefghjkmnpqrstuvwxyz"
	values, lo, hi := [2]float64{lon, lat}, [2]float64{-180, -90}, [2]float64{180, 90}

	// Interleave longitude and latitude bits; each five bits select one base32 character.
	var hash [7]byte
	bits := 0
	for i := range 35 {
		j := i % 2
		mid := (lo[j] + hi[j]) / 2
		bits <<= 1
		if values[j] >= mid {
			bits |= 1
			lo[j] = mid
		} else {
			hi[j] = mid
		}
		if i%5 == 4 {
			hash[i/5] = alphabet[bits]
			bits = 0
		}
	}
	return string(hash[:])
}
