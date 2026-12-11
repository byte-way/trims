package integrations

import (
	"context"
	"encoding/json"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// secretCredentialFields are the credential JSON keys that hold secrets and
// must be encrypted at rest. Non-secret fields (team, hub_id, scope, shopDomain,
// etc.) are left plaintext so they remain queryable in SQL.
var secretCredentialFields = map[string]bool{
	"accessToken":   true,
	"access_token":  true,
	"refreshToken":  true,
	"refresh_token": true,
	"writeKey":      true,
	"apiKey":        true,
	"api_key":       true,
	"token":         true,
	"clientSecret":  true,
	"client_secret": true,
	"secret":        true,
	"password":      true,
}

// EncryptCredentialSecrets returns the credentials JSON with known secret
// string fields encrypted. It is idempotent (skips already-encrypted values)
// and a no-op when cryptobox is not configured.
func EncryptCredentialSecrets(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || !cryptobox.Enabled() {
		return raw
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw // not a JSON object: leave as-is
	}
	changed := false
	for k, v := range obj {
		if !secretCredentialFields[k] {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil || s == "" {
			continue // not a non-empty string
		}
		if cryptobox.IsEncrypted(s) {
			continue
		}
		enc, err := cryptobox.Encrypt(s)
		if err != nil {
			continue
		}
		if b, err := json.Marshal(enc); err == nil {
			obj[k] = b
			changed = true
		}
	}
	if !changed {
		return raw
	}
	if out, err := json.Marshal(obj); err == nil {
		return out
	}
	return raw
}

// BackfillCredentialEncryption re-encrypts any plaintext secret fields in
// existing installed_integrations rows. Safe to run repeatedly (idempotent);
// best-effort: logs and continues on per-row errors.
func BackfillCredentialEncryption(ctx context.Context) {
	if !cryptobox.Enabled() || db.Pool == nil {
		return
	}
	rows, err := db.Pool.Query(ctx, `SELECT id::text, credentials FROM installed_integrations WHERE credentials IS NOT NULL`)
	if err != nil {
		zap.L().Warn("cred backfill: query failed", zap.Error(err))
		return
	}
	type item struct {
		id  string
		enc json.RawMessage
	}
	var toUpdate []item
	for rows.Next() {
		var id string
		var raw json.RawMessage
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		enc := EncryptCredentialSecrets(raw)
		if string(enc) != string(raw) {
			toUpdate = append(toUpdate, item{id: id, enc: enc})
		}
	}
	rows.Close()

	n := 0
	for _, it := range toUpdate {
		if _, err := db.Pool.Exec(ctx,
			`UPDATE installed_integrations SET credentials = $2::jsonb, updated_at = NOW() WHERE id = $1`,
			it.id, string(it.enc)); err != nil {
			zap.L().Warn("cred backfill: update failed", zap.String("id", it.id), zap.Error(err))
			continue
		}
		n++
	}
	if n > 0 {
		zap.L().Info("cred backfill: encrypted plaintext integration secrets", zap.Int("rows", n))
	}
}
