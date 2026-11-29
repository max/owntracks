package recorder

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const (
	legacyHistoryRows  = 10000
	legacyHistoryBytes = 4 << 20
	pageHistoryBytes   = 1 << 20
	singleHistoryBytes = 65 << 20
	historyBatchBytes  = 8 << 20
	historyBatchRows   = 256
)

var (
	errLegacyHistorySize = fiber.NewError(413, "history exceeds the legacy limit; narrow the query or use page_size")
	errPageHistorySize   = fiber.NewError(413, "report exceeds the page budget; retry with the same cursor and page_size=1, or start over with fewer fields")
	errSingleHistorySize = fiber.NewError(413, "report exceeds the history response limit; start over with fewer fields or use an authorized database export")
	errStoredHistorySize = fiber.NewError(413, "stored report exceeds the history read limit; use an authorized database export")
)

type historyRequest struct {
	owner principal
	historyFilter
	position historyPosition
	pageSize int
	limit    int
}

func (a app) history(c fiber.Ctx) error {
	owner := requestOwner(c)
	size, hasSize := lookupHistoryField(c, "page_size")
	token, hasCursor := lookupHistoryField(c, "cursor")
	var req historyRequest
	var err error
	if hasSize || hasCursor {
		req, err = a.pageRequest(c, owner, size, token, hasSize, hasCursor)
	} else {
		req, err = legacyHistoryRequest(c, owner)
	}
	if err != nil {
		return err
	}

	ctx := c.Context()
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return dbFailure(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout',
	 LEAST(2000, COALESCE(NULLIF(setting::int, 0), 2000))::text, true)
	 FROM pg_settings WHERE name='statement_timeout'`); err != nil {
		return dbFailure(err)
	}

	result, err := a.readHistory(ctx, tx, req)
	switch err {
	case nil:
	case errLegacyHistorySize, errPageHistorySize, errSingleHistorySize, errStoredHistorySize:
		return err
	default:
		return dbFailure(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return dbFailure(err)
	}
	return jsonBytes(c, result.body(req.pageSize > 0))
}

func legacyHistoryRequest(c fiber.Ctx, owner principal) (historyRequest, error) {
	if format := field(c, "format"); format != "" && format != "json" {
		return historyRequest{}, fiber.NewError(400, "unrecognized format\n")
	}
	now := time.Now()
	from, e1 := epoch(field(c, "from"), now.Add(-6*time.Hour))
	to, e2 := epoch(field(c, "to"), now)
	if e1 != nil || e2 != nil || from > to {
		return historyRequest{}, fiber.NewError(416, "impossible date/time ranges\n")
	}
	user, device := field(c, "user"), field(c, "device")
	if user == "" || device == "" {
		return historyRequest{}, fiber.NewError(416, "user and device are required\n")
	}
	limit, _ := strconv.Atoi(field(c, "limit"))
	return historyRequest{owner: owner, historyFilter: historyFilter{user, device, from, to, field(c, "fields")}, limit: limit}, nil
}

func (req historyRequest) batch(ctx context.Context, tx pgx.Tx, limit int) (pgx.Rows, error) {
	order, seek := "id ASC", ""
	args := []any{req.owner.id, req.User, req.Device, req.From, req.To, limit, historyBatchBytes, singleHistoryBytes}
	if req.pageSize > 0 {
		order = "tst DESC, id DESC"
		if req.position.ID != 0 {
			seek = " AND (tst,id)<($9,$10)"
			args = append(args, req.position.Tst, req.position.ID)
		}
	} else {
		if req.limit > 0 {
			order = "id DESC"
		}
		if req.position.ID != 0 {
			seek = " AND id>$9"
			if req.limit > 0 {
				seek = " AND id<$9"
			}
			args = append(args, req.position.ID)
		}
	}

	// Closing pgx rows drains unread results, so cap raw bytes per batch too.
	return tx.Query(ctx, `WITH candidates AS MATERIALIZED (
	 SELECT id,tst,octet_length(history_json) AS size FROM locations
	 WHERE device_id=(SELECT d.id FROM devices d JOIN users u ON u.id=d.user_id
	                  WHERE u.id=$1 AND u.username=$2 AND d.name=$3)
	 AND tst>$4 AND tst<$5`+seek+` ORDER BY `+order+` LIMIT ($6::int+1)
	), budget AS (
	 SELECT id,tst,size,row_number() OVER w AS n,count(*) OVER () AS total,sum(size) OVER w AS bytes
	 FROM candidates WINDOW w AS (ORDER BY `+order+` ROWS UNBOUNDED PRECEDING)
	)
	SELECT b.tst,b.id,b.n<b.total AS has_more,CASE WHEN b.size<=$8::int THEN l.history_json END
	FROM budget b JOIN locations l USING(id)
	WHERE b.n<=$6::int AND (b.n=1 OR b.bytes<=$7::int) ORDER BY b.`+order, args...)
}

type historyResult struct {
	data   []json.RawMessage
	bytes  int
	cursor string
}

func historyPrefix(page bool, count int) string {
	if !page && count > 0 {
		return `{"count":` + strconv.Itoa(count) + `,"data":[`
	}
	return `{"data":[`
}

func historySuffix(page bool, cursor string) string {
	if !page {
		return `],"status":200,"version":"` + version + `"}`
	}
	if cursor == "" {
		return `],"next_cursor":null}`
	}
	return `],"next_cursor":"` + cursor + `"}`
}

func (r historyResult) body(page bool) []byte {
	prefix, suffix := historyPrefix(page, len(r.data)), historySuffix(page, r.cursor)
	out := make([]byte, 0, len(prefix)+r.bytes+len(suffix))
	out = append(out, prefix...)
	for i, doc := range r.data {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, doc...)
	}
	return append(out, suffix...)
}

func (a app) readHistory(ctx context.Context, tx pgx.Tx, req historyRequest) (historyResult, error) {
	var result historyResult
	page := req.pageSize > 0
	maxRows, maxBytes := legacyHistoryRows, legacyHistoryBytes
	if page {
		maxRows, maxBytes = req.pageSize, pageHistoryBytes
		if maxRows == 1 {
			maxBytes = singleHistoryBytes
		}
	} else if req.limit > 0 {
		maxRows = min(maxRows, req.limit)
	}
	var fields []string
	if req.Fields != "" {
		fields = strings.Split(req.Fields, ",")
	}

	for len(result.data) < maxRows {
		rows, err := req.batch(ctx, tx, min(historyBatchRows, maxRows-len(result.data)))
		if err != nil {
			return result, err
		}
		more, err := a.readHistoryBatch(rows, &req, &result, fields, maxBytes)
		if err != nil || !more {
			return result, err
		}
	}
	if !page && (req.limit <= 0 || req.limit > maxRows) {
		return result, errLegacyHistorySize
	}
	return result, nil
}

func (a app) readHistoryBatch(rows pgx.Rows, req *historyRequest, result *historyResult, fields []string, maxBytes int) (bool, error) {
	defer rows.Close()
	page := req.pageSize > 0
	var more bool
	for rows.Next() {
		var pos historyPosition
		var doc json.RawMessage
		if err := rows.Scan(&pos.Tst, &pos.ID, &more, &doc); err != nil {
			return false, err
		}
		var cursor string
		if page && more {
			cursor = encodeCursor(a.cursorKey, historyCursor{req.owner.id, req.historyFilter, pos})
		}
		if doc != nil {
			var err error
			if len(fields) > 0 {
				doc, err = project(doc, fields)
			} else {
				doc, err = json.Marshal(doc)
			}
			if err != nil {
				return false, err
			}
			count := len(result.data) + 1
			size := result.bytes + len(doc)
			if count > 1 {
				size++
			}
			if len(historyPrefix(page, count))+size+len(historySuffix(page, cursor)) <= maxBytes {
				result.data = append(result.data, doc)
				result.bytes, result.cursor, req.position = size, cursor, pos
				continue
			}
		}

		switch {
		case !page:
			return false, errLegacyHistorySize
		case len(result.data) > 0:
			return false, nil
		case doc == nil:
			return false, errStoredHistorySize
		case req.pageSize == 1:
			return false, errSingleHistorySize
		default:
			return false, errPageHistorySize
		}
	}
	return more, rows.Err()
}
