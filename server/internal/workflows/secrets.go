package workflows

import (
	"context"
	"encoding/json"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// actionSecretFields are keys inside a workflow's action_data JSON that hold
// secrets (e.g. the send_webhook HMAC signing secret) and must be encrypted at
// rest. Non-secret fields (text, tagName, ...) are left untouched.
//
// url is a secret too: for send_slack it is a Slack incoming-webhook URL, and
// Zapier or Make catch hooks work the same way. Anyone holding it can post into
// that channel or flow, so it is encrypted and blanked for viewers like the
// other secrets.
var actionSecretFields = map[string]bool{
	"secret":       true,
	"token":        true,
	"apiKey":       true,
	"api_key":      true,
	"accessToken":  true,
	"access_token": true,
	"url":          true,
}

func transformActionSecrets(raw json.RawMessage, fn func(string) string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw // not a JSON object
	}
	changed := false
	for k, v := range obj {
		if !actionSecretFields[k] {
			continue
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil || s == "" {
			continue
		}
		out := fn(s)
		if out == s {
			continue
		}
		if b, err := json.Marshal(out); err == nil {
			obj[k] = b
			changed = true
		}
	}
	if !changed {
		return raw
	}
	if b, err := json.Marshal(obj); err == nil {
		return b
	}
	return raw
}

// EncryptActionSecrets encrypts secret fields for storage (idempotent, no-op
// when cryptobox is disabled).
func EncryptActionSecrets(raw json.RawMessage) json.RawMessage {
	if !cryptobox.Enabled() {
		return raw
	}
	return transformActionSecrets(raw, cryptobox.EncryptOrSelf)
}

// DecryptActionSecrets decrypts secret fields for use / display (tolerant of
// legacy plaintext).
func DecryptActionSecrets(raw json.RawMessage) json.RawMessage {
	return transformActionSecrets(raw, cryptobox.MaybeDecrypt)
}

// RedactActionSecrets blanks secret fields for callers who may read a workflow
// but not edit it.
func RedactActionSecrets(raw json.RawMessage) json.RawMessage {
	return transformActionSecrets(raw, func(string) string { return "" })
}

// BackfillActionSecretEncryption encrypts any plaintext action_data secrets in
// existing workflows. Idempotent, best-effort.
func BackfillActionSecretEncryption(ctx context.Context) {
	if !cryptobox.Enabled() || db.Pool == nil {
		return
	}
	rows, err := db.Pool.Query(ctx, `SELECT id::text, action_data FROM workflows WHERE action_data IS NOT NULL`)
	if err != nil {
		zap.L().Warn("workflow secret backfill: query failed", zap.Error(err))
		return
	}
	type item struct {
		id  string
		enc json.RawMessage
	}
	var pending []item
	for rows.Next() {
		var id string
		var raw json.RawMessage
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		enc := EncryptActionSecrets(raw)
		if string(enc) != string(raw) {
			pending = append(pending, item{id: id, enc: enc})
		}
	}
	rows.Close()

	n := 0
	for _, it := range pending {
		if _, err := db.Pool.Exec(ctx,
			`UPDATE workflows SET action_data = $2::jsonb, updated_at = NOW() WHERE id::text = $1`,
			it.id, string(it.enc)); err != nil {
			zap.L().Warn("workflow secret backfill: update failed", zap.String("id", it.id), zap.Error(err))
			continue
		}
		n++
	}
	if n > 0 {
		zap.L().Info("workflow secret backfill: encrypted plaintext action secrets", zap.Int("rows", n))
	}
}
