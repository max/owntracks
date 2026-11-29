package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHistoryCursor(t *testing.T) {
	key := []byte(strings.Repeat("test-key", 4))
	original := historyCursor{1, historyFilter{"alice", "phone", 10, 20, "tag"}, historyPosition{15, 41}}
	token := encodeCursor(key, original)
	if decoded, ok := decodeCursor(key, token); !ok || decoded != original {
		t.Fatalf("cursor did not round-trip: %+v, %t", decoded, ok)
	}
	if _, ok := decodeCursor([]byte("another key"), token); ok {
		t.Fatal("cursor verified under another signing key")
	}
	sig := strings.LastIndexByte(token, '.') + 1
	other := byte('A')
	if token[sig] == other {
		other = 'B'
	}
	tampered := token[:sig] + string(other) + token[sig+1:]
	if _, ok := decodeCursor(key, tampered); ok {
		t.Fatal("cursor accepted a modified signature")
	}
}

func TestHistoryPostgres(t *testing.T) {
	dsn := os.Getenv("RECORDER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set RECORDER_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	t.Setenv("RECORDER_CURSOR_KEY", strings.Repeat("test-key", 4))
	for _, mode := range []pgx.QueryExecMode{pgx.QueryExecModeExec, pgx.QueryExecModeCacheStatement} {
		t.Run(mode.String(), func(t *testing.T) {
			ctx := context.Background()
			admin, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer admin.Close(ctx)
			schema := pgx.Identifier{fmt.Sprintf("history_%d", time.Now().UnixNano())}.Sanitize()
			if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
				t.Fatal(err)
			}
			defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")

			cfg, err := pgxpool.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			cfg.MaxConns = 1
			cfg.ConnConfig.DefaultQueryExecMode = mode
			cfg.ConnConfig.RuntimeParams["search_path"] = schema
			cfg.ConnConfig.RuntimeParams["statement_timeout"] = "15s"
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			paths, err := filepath.Glob("../../migrations/*.sql")
			if err != nil || len(paths) == 0 {
				t.Fatalf("find migrations: %v", err)
			}
			for _, path := range paths {
				script, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				up, _, _ := strings.Cut(string(script), "-- +goose Down")
				exec(up, pgx.QueryExecModeSimpleProtocol)
			}

			digest := sha256.Sum256([]byte("synthetic-token"))
			exec(`INSERT INTO users(username,token_digest) VALUES ('alice',$1),('bob',$1)`, digest[:])
			seed := func(user, device string, ts int64, lat int, tag string, image int) {
				t.Helper()
				exec(`INSERT INTO locations(device_id,tst,lat,lon,history_json)
				VALUES ((SELECT id FROM devices WHERE user_id=(SELECT id FROM users WHERE username=$1) AND name=$2),
				$3,$4,0,json_build_object('tag',$5::text,'image',repeat('x',$6::int))::text)`, user, device, ts, lat, tag, image)
			}
			exec(`INSERT INTO devices(user_id,name) SELECT id,'phone' FROM users`)
			exec(`INSERT INTO devices(user_id,name) SELECT id,'watch' FROM users WHERE username='alice'`)

			makeHandler := func() http.Handler {
				t.Helper()
				a, err := New(db)
				if err != nil {
					t.Fatal(err)
				}
				return adaptor.FiberApp(a)
			}
			h := makeHandler()
			get := func(user, query string, want int) string {
				t.Helper()
				r := httptest.NewRequest("GET", "/api/0/locations?"+query, nil)
				r.SetBasicAuth(user, "synthetic-token")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					b, _ := io.ReadAll(io.LimitReader(w.Body, 512))
					t.Fatalf("query %q: got HTTP %d, want %d: %s", query, w.Code, want, b)
				}
				return w.Body.String()
			}
			page := func(query string, wantTags string, wantNext bool) string {
				t.Helper()
				var out struct {
					Data []struct{ Tag string }
					Next *string `json:"next_cursor"`
				}
				body := get("alice", query, 200)
				if err := json.Unmarshal([]byte(body), &out); err != nil {
					t.Fatal(err)
				}
				var tags []string
				for _, doc := range out.Data {
					tags = append(tags, doc.Tag)
				}
				if strings.Join(tags, ",") != wantTags || (out.Next != nil) != wantNext || out.Data == nil || !strings.Contains(body, `"next_cursor":`) {
					t.Fatalf("got tags %q, next cursor present %t; want %q, %t", tags, out.Next != nil, wantTags, wantNext)
				}
				if out.Next != nil {
					return "cursor=" + url.QueryEscape(*out.Next)
				}
				return ""
			}

			const base = "user=alice&device=phone&from=2024-01-01T00:00:00Z&to=2024-01-01T00:01:00Z"
			const start = 1704067200
			seed("alice", "phone", start+3, 1, "tie-first", 0)
			seed("alice", "phone", start+1, 1, "old", 0)
			seed("alice", "phone", start+3, 2, "tie-second", 0)
			seed("alice", "phone", start+4, 1, "new", 0)
			seed("alice", "phone", start, 1, "from excluded", 0)
			seed("alice", "phone", start+60, 1, "to excluded", 0)
			first := base + "&fields=tag&page_size=2"
			next := page(first, "new,tie-second", true)
			beforeFirst, beforeNext := get("alice", first, 200), get("alice", next, 200)
			seed("bob", "phone", start+3, 2, "foreign sentinel", 0)
			seed("alice", "watch", start+2, 2, "device sentinel", 0)
			h = makeHandler()
			if get("alice", first, 200) != beforeFirst || get("alice", next, 200) != beforeNext {
				t.Fatal("adding unrelated reports changed a page")
			}
			page(next+"&page_size=3", "tie-first,old", false)
			page(strings.Replace(base, "user=alice", "user=bob", 1)+"&page_size=2", "", false)
			get("bob", next, 400)
			for _, extra := range []string{"&device=watch", "&user=bob", "&fields=image", "&fields=", "&to=2025-01", "&from=invalid", "&limit=1", "&page_size=1001", "&page_size="} {
				get("alice", next+extra, 400)
			}
			get("alice", next+"!", 400)
			get("alice", "cursor=", 400)
			get("alice", base+"&page_size=0", 400)
			if got := get("alice", base+"&fields=tag", 200); got != `{"count":4,"data":[{"tag":"tie-first"},{"tag":"old"},{"tag":"tie-second"},{"tag":"new"}],"status":200,"version":"1.0.7"}` {
				t.Fatalf("legacy insertion order/wire shape changed: %s", got)
			}
			if got := get("alice", base+"&fields=tag&limit=2", 200); !strings.Contains(got, `[{"tag":"new"},{"tag":"tie-second"}]`) {
				t.Fatalf("legacy limited order changed: %s", got)
			}

			seed("alice", "phone", start+2, 1, "big", 5<<20)
			page(first, "new,tie-second", true)
			page(base+"&fields=tag&page_size=20", "new,tie-second,tie-first,big,old", false)
			largeNext := page(base+"&page_size=20", "new,tie-second,tie-first", true)
			get("alice", largeNext, 413)
			oversizeRetry := largeNext + "&page_size=1"
			if got := len(get("alice", oversizeRetry, 200)); got <= pageHistoryBytes || got > singleHistoryBytes {
				t.Fatalf("unexpected singleton size: %d", got)
			}
			page(page(oversizeRetry, "big", true), "old", false)
			get("alice", base, 413)
			seed("alice", "phone", start+5, 1, "over singleton cap", singleHistoryBytes)
			get("alice", base+"&page_size=1", 413)

			const watch = "user=alice&device=watch&from=2024-01-01T00:00:10Z&to=2024-01-01T00:01:00Z&page_size=2"
			seed("alice", "watch", start+12, 1, "later", 600<<10)
			seed("alice", "watch", start+11, 1, "earlier", 600<<10)
			page(page(watch, "later", true), "earlier", false)
			page(watch+"&fields=tag", "later,earlier", false)

			// Advancing the clock past the original lower bound must not drop a fix.
			seed("alice", "watch", time.Now().Unix()-20, 1, "previous", 0)
			seed("alice", "watch", time.Now().Unix()-10, 1, "recent", 0)
			frozen := page("user=alice&device=watch&fields=tag&page_size=1", "recent", true)
			cursor, ok := decodeCursor([]byte(os.Getenv("RECORDER_CURSOR_KEY")), strings.TrimPrefix(frozen, "cursor="))
			if !ok {
				t.Fatal("could not read test cursor bounds")
			}
			seed("alice", "watch", cursor.From+1, 1, "near lower bound", 0)
			time.Sleep(time.Until(time.Unix(cursor.From+1, 0).Add(6 * time.Hour)))
			page(frozen, "previous,near lower bound", false)

			exec(`INSERT INTO locations(device_id,tst,lat,lon,history_json)
			SELECT d.id,1704153600+n,1,0,'{}' FROM generate_series(1,10001) n
			CROSS JOIN devices d JOIN users u ON u.id=d.user_id WHERE u.username='alice' AND d.name='phone'`)
			const many = "user=alice&device=phone&from=2024-01-02&to=2024-01-03"
			get("alice", many, 413)
			get("alice", many+"&limit=10001", 413)
			if got := get("alice", many+"&limit=10000", 200); !strings.HasPrefix(got, `{"count":10000,`) {
				t.Fatal("legacy explicit limit did not return 10000 rows")
			}

			if _, err := admin.Exec(ctx, "BEGIN; LOCK TABLE "+schema+".locations IN ACCESS EXCLUSIVE MODE"); err != nil {
				t.Fatal(err)
			}
			defer admin.Exec(ctx, "ROLLBACK")
			for _, tc := range []struct {
				setting  string
				min, max time.Duration
			}{
				{"15s", 1500 * time.Millisecond, 4 * time.Second},
				{"500ms", 250 * time.Millisecond, 1500 * time.Millisecond},
			} {
				exec(`SELECT set_config('statement_timeout',$1,false)`, tc.setting)
				started := time.Now()
				get("alice", many+"&page_size=2", 503)
				if elapsed := time.Since(started); elapsed < tc.min || elapsed > tc.max {
					t.Errorf("with %s configured, statement took %v, want between %v and %v", tc.setting, elapsed, tc.min, tc.max)
				}
				var timeout string
				if err := db.QueryRow(ctx, `SHOW statement_timeout`).Scan(&timeout); err != nil || timeout != tc.setting {
					t.Errorf("pooled statement_timeout = %q, error %v; want %s", timeout, err, tc.setting)
				}
			}
		})
	}
}
