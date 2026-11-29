package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

var name = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,63}$`)

type principal struct {
	id   int64
	name string
}

type principalKey struct{}

func requestOwner(c fiber.Ctx) principal {
	return c.Locals(principalKey{}).(principal)
}

func (a app) auth(c fiber.Ctx) error {
	scheme, value, _ := strings.Cut(c.Get("Authorization"), " ")
	raw, err := base64.StdEncoding.DecodeString(value)
	user, token, hasToken := strings.Cut(string(raw), ":")
	c.Set("Cache-Control", "private, no-store")

	ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
	defer cancel()
	c.SetContext(ctx)

	if strings.EqualFold(scheme, "Basic") && err == nil && hasToken && token != "" && name.MatchString(user) {
		owner := principal{name: user}
		digest := sha256.Sum256([]byte(token))
		err = a.db.QueryRow(ctx, "SELECT id FROM users WHERE username=$1 AND token_digest=$2", user, digest[:]).Scan(&owner.id)
		if err == nil {
			c.Locals(principalKey{}, owner)
			return c.Next()
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return dbFailure(err)
		}
	}

	c.Set("WWW-Authenticate", `Basic realm="OwnTracks"`)
	return c.SendStatus(401)
}
