package recorder

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

func (a app) last(c fiber.Ctx) error {
	user, device := field(c, "user"), field(c, "device")
	q := `SELECT latest_json FROM latest h JOIN devices d ON d.id=h.device_id JOIN users u ON u.id=d.user_id
	WHERE u.id=$1 AND ($2='' OR u.username=$2) AND ($3='' OR ($2<>'' AND d.name=$3)) ORDER BY d.name`
	rows, err := a.db.Query(c.Context(), q, requestOwner(c).id, user, device)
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
     FROM locations l JOIN devices d ON d.id=l.device_id JOIN users u ON u.id=d.user_id WHERE username=$1 AND d.name=$2 AND u.id=$4) AS files
    WHERE month <= to_char(to_timestamp($3::bigint) AT TIME ZONE 'UTC','YYYY-MM')`, user, device, to, requestOwner(c).id).Scan(&values)
		if err != nil {
			return dbFailure(err)
		}
	} else {
		err := a.db.QueryRow(c.Context(), `SELECT array_agg(value ORDER BY value) FROM
   (SELECT DISTINCT CASE WHEN $1='' THEN username ELSE d.name END AS value FROM devices d JOIN users u ON u.id=d.user_id WHERE u.id=$2 AND ($1='' OR username=$1)) AS names`, user, requestOwner(c).id).Scan(&values)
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
	q := `SELECT history_json FROM locations l JOIN devices d ON d.id=l.device_id JOIN users u ON u.id=d.user_id WHERE username=$1 AND d.name=$2 AND tst>$3 AND tst<$4 AND u.id=$5 ORDER BY l.id`
	args := []any{user, device, from, to, requestOwner(c).id}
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
