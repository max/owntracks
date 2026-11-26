package recorder

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"
)

// IssueToken creates a login or explicitly replaces an existing user's token.
// Only a successful write can return the plaintext; there is no recovery path.
func IssueToken(ctx context.Context, username string, rotate bool) (string, error) {
	if !name.MatchString(username) {
		return "", errors.New("invalid username")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := OpenDB(ctx)
	if err != nil {
		return "", err
	}
	defer db.Close()

	var secret [32]byte
	rand.Read(secret[:])
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	digest := sha256.Sum256([]byte(token))
	q := `INSERT INTO users(username,token_digest) VALUES($1,$2) ON CONFLICT DO NOTHING`
	if rotate {
		q = `UPDATE users SET token_digest=$2 WHERE username=$1`
	}
	result, err := db.Exec(ctx, q, username, digest[:])
	if err != nil {
		return "", errors.New("could not update credential: check database connectivity, migrations and privileges")
	}
	if result.RowsAffected() != 1 {
		if rotate {
			return "", errors.New("user does not exist")
		}
		return "", errors.New("user already exists; use user rotate to replace their token")
	}
	return token, nil
}
