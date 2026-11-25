// Package recorder implements the OwnTracks HTTP API shared by the VPS and Vercel entry points.
package recorder

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const version = "1.0.7" // Recorder API compatibility version.

var name = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,63}$`)

type app struct {
	db          *pgxpool.Pool
	credentials map[string][32]byte
}

// New builds the API and its connection pool. Schema migrations run separately.
func New(ctx context.Context) (*fiber.App, error) {
	users := map[string]string{}
	if raw, ok := os.LookupEnv("RECORDER_USERS"); ok {
		if err := json.Unmarshal([]byte(raw), &users); err != nil {
			return nil, errors.New("invalid RECORDER_USERS")
		}
	} else {
		users[os.Getenv("RECORDER_USER")] = os.Getenv("RECORDER_PASSWORD")
	}
	if len(users) == 0 || os.Getenv("DATABASE_URL") == "" {
		return nil, errors.New("database and credentials required")
	}

	credentials := make(map[string][32]byte, len(users))
	for user, pass := range users {
		if !name.MatchString(user) || pass == "" {
			return nil, errors.New("invalid recorder credentials")
		}
		credentials[user] = sha256.Sum256([]byte(user + ":" + pass))
	}

	config, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL")
	}

	// Avoid relying on prepared statements surviving across pooled transactions.
	if os.Getenv("PGX_EXEC_MODE") != "prepared" {
		config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	config.MaxConns = min(config.MaxConns, 8)
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}

	a := app{db, credentials}
	f := fiber.New(fiber.Config{BodyLimit: 64 << 10})
	f.Get("/healthz", func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			return c.SendStatus(503)
		}
		return c.SendStatus(204)
	})

	f.Use(a.auth)
	f.Post("/pub", a.publish)
	for path, handler := range map[string]fiber.Handler{
		"last":      a.last,
		"locations": a.history,
		"list":      a.list,
		"version":   func(c fiber.Ctx) error { return c.JSON(fiber.Map{"version": version, "git": "owntracks-go"}) },
	} {
		f.Get("/api/0/"+path, handler)
		f.Post("/api/0/"+path, handler)
	}
	return f, nil
}

func (a app) auth(c fiber.Ctx) error {
	scheme, value, _ := strings.Cut(c.Get("Authorization"), " ")
	raw, err := base64.StdEncoding.DecodeString(value)
	user, _, _ := strings.Cut(string(raw), ":")
	want, ok := a.credentials[user]
	sum := sha256.Sum256(raw)
	if !strings.EqualFold(scheme, "Basic") || err != nil || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 || !ok {
		c.Set("WWW-Authenticate", `Basic realm="OwnTracks"`)
		return c.SendStatus(401)
	}

	// Read filters may narrow this account’s results, never widen them.
	c.Locals("owner", user)
	c.Set("Cache-Control", "private, no-store")

	ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
	defer cancel()
	c.SetContext(ctx)
	return c.Next()
}

func field(c fiber.Ctx, key string) string {
	if v := c.Query(key); v != "" {
		return v
	}
	if v := c.FormValue(key); v != "" {
		return v
	}
	return c.Get("X-Limit-" + key)
}

func jsonBytes(c fiber.Ctx, b []byte) error {
	c.Type("json")
	return c.Send(b)
}

func dbFailure(err error) error {
	log.Printf("database operation failed: %T", err)
	return fiber.ErrServiceUnavailable
}

func (a app) publish(c fiber.Ctx) error {
	user, device := field(c, "u"), field(c, "d")
	if user != "" && user != c.Locals("owner").(string) {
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
	user = c.Locals("owner").(string)
	delete(doc, "isorcv")
	set("username", user)
	set("device", device)
	set("topic", "owntracks/"+user+"/"+device)
	head, _ := json.Marshal(doc)

	// One commit records the fix and advances the map marker. A replay creates no row;
	// a late fix stays in history but cannot move the marker backwards.
	_, err := a.db.Exec(c.Context(), `WITH point AS (
	 INSERT INTO locations(device_id,tst,lat,lon,history_json) VALUES(recorder_device($1,$2),$3,$4,$5,$6)
	 ON CONFLICT(device_id,tst,lat,lon) DO NOTHING RETURNING device_id,id,tst)
	 INSERT INTO latest(device_id,id,tst,latest_json) SELECT device_id,id,tst,$7 FROM point
	 ON CONFLICT(device_id) DO UPDATE SET id=excluded.id,tst=excluded.tst,latest_json=excluded.latest_json
	 WHERE latest.tst<excluded.tst`, user, device, p.Tst, *p.Lat, *p.Lon, string(history), string(head))
	if err != nil {
		return dbFailure(err)
	}
	return jsonBytes(c, []byte("[]"))
}

func (a app) last(c fiber.Ctx) error {
	user, device := field(c, "user"), field(c, "device")
	q := `SELECT latest_json FROM latest h JOIN devices d ON d.id=h.device_id JOIN users u ON u.id=d.user_id
	WHERE u.username=$1 AND ($2='' OR u.username=$2) AND ($3='' OR ($2<>'' AND d.name=$3)) ORDER BY d.name`
	rows, err := a.db.Query(c.Context(), q, c.Locals("owner"), user, device)
	data, err := collect(rows, err, field(c, "fields"))
	if err != nil {
		return dbFailure(err)
	}

	// Recorder returns an empty object for an empty, unfiltered map.
	if len(data) == 0 && user == "" && device == "" {
		return jsonBytes(c, []byte("{}"))
	}
	return c.JSON(data)
}

func (a app) list(c fiber.Ctx) error {
	user, device := field(c, "user"), field(c, "device")
	now := time.Now()
	to, err := epoch(field(c, "to"), now)
	from, fromErr := epoch(field(c, "from"), now.Add(-6*time.Hour))
	if err != nil || fromErr != nil || from > to {
		return c.Status(416).SendString("impossible date/time ranges\n")
	}

	// With a device selected, emulate Recorder’s monthly file listing without storing files.
	var values []string
	if device != "" {
		err := a.db.QueryRow(c.Context(), `SELECT array_agg('/store/rec/' || $1 || '/' || $2 || '/' || month || '.rec' ORDER BY month) FROM
    (SELECT DISTINCT to_char(to_timestamp(tst) AT TIME ZONE 'UTC','YYYY-MM') AS month
     FROM locations l JOIN devices d ON d.id=l.device_id JOIN users u ON u.id=d.user_id WHERE username=$1 AND d.name=$2 AND username=$4) AS files
    WHERE month <= to_char(to_timestamp($3::bigint) AT TIME ZONE 'UTC','YYYY-MM')`, user, device, to, c.Locals("owner")).Scan(&values)
		if err != nil {
			return dbFailure(err)
		}
	} else {
		err := a.db.QueryRow(c.Context(), `SELECT array_agg(value ORDER BY value) FROM
   (SELECT DISTINCT CASE WHEN $1='' THEN username ELSE d.name END AS value FROM devices d JOIN users u ON u.id=d.user_id WHERE username=$2 AND ($1='' OR username=$1)) AS names`, user, c.Locals("owner")).Scan(&values)
		if err != nil {
			return dbFailure(err)
		}
	}

	if values == nil {
		if device != "" {
			return c.JSON(fiber.Map{"error": "Cannot lsscan requested directory"})
		}
		return c.JSON(fiber.Map{"error": "Cannot open requested directory"})
	}
	return c.JSON(fiber.Map{"results": values})
}

func (a app) history(c fiber.Ctx) error {
	format := field(c, "format")
	if format != "" && format != "json" {
		return c.Status(400).SendString("unrecognized format\n")
	}

	now := time.Now()
	from, e1 := epoch(field(c, "from"), now.Add(-6*time.Hour))
	to, e2 := epoch(field(c, "to"), now)
	if e1 != nil || e2 != nil || from > to {
		return c.Status(416).SendString("impossible date/time ranges\n")
	}

	user, device := field(c, "user"), field(c, "device")
	if user == "" || device == "" {
		return c.Status(416).SendString("user and device are required\n")
	}

	// Recorder excludes both time boundaries. A positive limit reads newest insertions first.
	limit, _ := strconv.Atoi(field(c, "limit"))
	q := `SELECT history_json FROM locations l JOIN devices d ON d.id=l.device_id JOIN users u ON u.id=d.user_id WHERE username=$1 AND d.name=$2 AND tst>$3 AND tst<$4 AND username=$5 ORDER BY l.id`
	args := []any{user, device, from, to, c.Locals("owner")}
	if limit > 0 {
		q += ` DESC LIMIT $6`
		args = append(args, limit)
	}

	rows, err := a.db.Query(c.Context(), q, args...)
	data, err := collect(rows, err, field(c, "fields"))
	if err != nil {
		return dbFailure(err)
	}

	out := fiber.Map{"status": 200, "version": version, "data": data}
	if len(data) > 0 {
		out["count"] = len(data)
	}
	return c.JSON(out)
}

func collect(rows pgx.Rows, err error, fields string) ([]json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Full reports are already JSON. Only decode them when the caller asks for named fields.
	out := []json.RawMessage{}
	names := strings.Split(fields, ",")
	for rows.Next() {
		var b json.RawMessage
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}

		if fields != "" {
			var all map[string]json.RawMessage
			if err := json.Unmarshal(b, &all); err != nil {
				return nil, err
			}
			selected := make(map[string]json.RawMessage, len(names))
			for _, k := range names {
				if v, ok := all[k]; ok {
					selected[k] = v
				}
			}
			b, _ = json.Marshal(selected)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func epoch(s string, fallback time.Time) (int64, error) {
	if s == "" {
		return fallback.Unix(), nil
	}

	s = strings.Replace(s, "t", "T", 1)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02T15", "2006-01-02", "2006-01"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix(), nil
		}
	}
	return 0, errors.New("invalid date")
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
