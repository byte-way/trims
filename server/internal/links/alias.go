package links

import (
	"context"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// AliasReuseCooldown is how long a platform-domain alias stays reserved for its
// previous owner after the link using it is deleted.
//
// Platform aliases (trims.app/<alias>) are one global namespace, and deleting a
// link freed its alias at once: the unique index only covers live rows. Printed QR
// codes, flyers and old emails keep pointing at trims.app/<alias>, so whoever
// registered the alias next received that traffic. The previous owner may reuse
// the alias straight away; everyone else waits out the cool-down.
const AliasReuseCooldown = 90 * 24 * time.Hour

// platformAliasCooldownSQL finds which of $1 belonged to a platform link deleted
// after $4 whose owner is not the caller. The owner of a workspace link is its
// workspace ($3); the owner of a personal link is its user ($2). An anonymous
// caller passes "" for both and so matches no owner.
const platformAliasCooldownSQL = `
SELECT DISTINCT alias FROM links
 WHERE alias = ANY($1::text[])
   AND domain_id IS NULL
   AND deleted_at IS NOT NULL
   AND deleted_at > $4::timestamptz
   AND NOT (
         (workspace_id IS NOT NULL AND workspace_id::text = $3)
      OR (workspace_id IS NULL AND user_id IS NOT NULL AND user_id::text = $2)
   )`

// PlatformAliasesInCooldown reports which of aliases are still reserved for
// someone else's recently deleted platform link. userID and workspaceID describe
// the caller and the workspace the new link goes into ("" when there is none).
func PlatformAliasesInCooldown(ctx context.Context, aliases []string, userID, workspaceID string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(aliases) == 0 || db.Pool == nil {
		return out, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx, platformAliasCooldownSQL,
		aliases, userID, workspaceID, time.Now().Add(-AliasReuseCooldown).UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out[a] = true
	}
	return out, rows.Err()
}

// PlatformAliasInCooldown is PlatformAliasesInCooldown for one alias.
func PlatformAliasInCooldown(ctx context.Context, alias, userID, workspaceID string) (bool, error) {
	m, err := PlatformAliasesInCooldown(ctx, []string{alias}, userID, workspaceID)
	if err != nil {
		return false, err
	}
	return m[alias], nil
}
