package recorder

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

const (
	defaultPageSize = 500
	maxPageSize     = 1000
	maxFieldsBytes  = 512
	maxCursorBytes  = 6144
	cursorVersion   = "1."
)

type historyFilter struct {
	User   string `json:"u"`
	Device string `json:"d"`
	From   int64  `json:"f"`
	To     int64  `json:"t"`
	Fields string `json:"p,omitempty"`
}

type historyPosition struct {
	Tst int64 `json:"s"`
	ID  int64 `json:"i"`
}

type historyCursor struct {
	Owner int64 `json:"o"`
	historyFilter
	historyPosition
}

var cursorEncoding = base64.RawURLEncoding.Strict()

func signCursor(key []byte, payload string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func encodeCursor(key []byte, cursor historyCursor) string {
	b, _ := json.Marshal(cursor)
	payload := cursorVersion + cursorEncoding.EncodeToString(b)
	return payload + "." + cursorEncoding.EncodeToString(signCursor(key, payload))
}

func decodeCursor(key []byte, token string) (historyCursor, bool) {
	var cursor historyCursor
	if !strings.HasPrefix(token, cursorVersion) || len(token) > maxCursorBytes || strings.ContainsAny(token, "\r\n") {
		return cursor, false
	}
	i := strings.LastIndexByte(token, '.')
	if i < len(cursorVersion) {
		return cursor, false
	}
	payload := token[:i]
	sig, err := cursorEncoding.DecodeString(token[i+1:])
	if err != nil || !hmac.Equal(sig, signCursor(key, payload)) {
		return cursor, false
	}
	b, err := cursorEncoding.DecodeString(payload[len(cursorVersion):])
	if err != nil || json.Unmarshal(b, &cursor) != nil {
		return historyCursor{}, false
	}
	return cursor, true
}

func lookupHistoryField(c fiber.Ctx, key string) (string, bool) {
	if q := c.RequestCtx().QueryArgs(); q.Has(key) {
		return string(q.Peek(key)), true
	}
	if form := c.Request().PostArgs(); form.Has(key) {
		return string(form.Peek(key)), true
	}
	if len(c.Request().Header.MultipartFormBoundary()) > 0 {
		if form, err := c.MultipartForm(); err == nil {
			if values := form.Value[key]; len(values) > 0 {
				return values[0], true
			}
		}
	}
	if headers := c.Request().Header.PeekAll("X-Limit-" + key); len(headers) > 0 {
		return string(headers[0]), true
	}
	return "", false
}

func (a app) pageRequest(c fiber.Ctx, owner principal, size, token string, hasSize, hasCursor bool) (historyRequest, error) {
	req := historyRequest{owner: owner, pageSize: defaultPageSize}
	if hasSize {
		n, err := strconv.Atoi(size)
		if err != nil || n < 1 || n > maxPageSize {
			return req, fiber.NewError(400, "page_size must be between 1 and 1000")
		}
		req.pageSize = n
	}
	if _, supplied := lookupHistoryField(c, "limit"); supplied {
		return req, fiber.NewError(400, "limit cannot be combined with pagination")
	}
	if format, _ := lookupHistoryField(c, "format"); format != "" && format != "json" {
		return req, fiber.NewError(400, "unrecognized format")
	}
	if len(a.cursorKey) < 32 {
		return req, fiber.NewError(503, "history pagination is not configured")
	}

	now := time.Now()
	req.From, req.To = now.Add(-6*time.Hour).Unix(), now.Unix()
	if hasCursor {
		cursor, ok := decodeCursor(a.cursorKey, token)
		if !ok || cursor.Owner != owner.id {
			return req, fiber.NewError(400, "invalid cursor")
		}
		req.historyFilter, req.position = cursor.historyFilter, cursor.historyPosition
	}

	for _, filter := range []struct {
		key string
		dst *string
	}{
		{"user", &req.User}, {"device", &req.Device}, {"fields", &req.Fields},
	} {
		if value, supplied := lookupHistoryField(c, filter.key); supplied {
			if hasCursor && value != *filter.dst {
				return req, fiber.NewError(400, "cursor filters do not match")
			}
			*filter.dst = value
		}
	}
	for _, bound := range []struct {
		key string
		dst *int64
	}{
		{"from", &req.From}, {"to", &req.To},
	} {
		if value, supplied := lookupHistoryField(c, bound.key); supplied {
			t, err := epoch(value, now)
			if value == "" || err != nil || (hasCursor && t != *bound.dst) {
				return req, fiber.NewError(400, "invalid or mismatched history bounds")
			}
			*bound.dst = t
		}
	}
	if !name.MatchString(req.User) || !name.MatchString(req.Device) || req.From > req.To ||
		len(req.Fields) > maxFieldsBytes || !utf8.ValidString(req.Fields) {
		return req, fiber.NewError(400, "invalid history filters")
	}
	return req, nil
}
