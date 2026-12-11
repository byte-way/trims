package webhooks

import (
	"context"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// BackfillSecretEncryption encrypts any plaintext secrets in webhook_configs
// rows written before encryption-at-rest. Idempotent (skips already-encrypted
// values) and best-effort. The dispatcher decrypts tolerantly, so this can run
// safely while deliveries are in flight.
func BackfillSecretEncryption(ctx context.Context) {
	if !cryptobox.Enabled() || db.Pool == nil {
		return
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT id::text, secret FROM webhook_configs WHERE secret IS NOT NULL AND secret <> ''`)
	if err != nil {
		zap.L().Warn("webhook secret backfill: query failed", zap.Error(err))
		return
	}
	type item struct{ id, enc string }
	var pending []item
	for rows.Next() {
		var id, secret string
		if rows.Scan(&id, &secret) != nil {
			continue
		}
		if cryptobox.IsEncrypted(secret) {
			continue
		}
		enc := cryptobox.EncryptOrSelf(secret)
		if enc != secret {
			pending = append(pending, item{id: id, enc: enc})
		}
	}
	rows.Close()

	n := 0
	for _, it := range pending {
		if _, err := db.Pool.Exec(ctx,
			`UPDATE webhook_configs SET secret = $2 WHERE id::text = $1`, it.id, it.enc); err != nil {
			zap.L().Warn("webhook secret backfill: update failed", zap.String("id", it.id), zap.Error(err))
			continue
		}
		n++
	}
	if n > 0 {
		zap.L().Info("webhook secret backfill: encrypted plaintext secrets", zap.Int("rows", n))
	}
}
