package conversions

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// findCustomerByExternalID follows the identity asserted by the browser before
// falling back to customers created by older API integrations. An email-first
// visitor keeps a synthetic customers.external_id when identify() later supplies
// the site's user ID; that ID lives in identities. Identity mappings also follow
// merges, while the absorbed customer's external_id remains on its old row.
func findCustomerByExternalID(ctx context.Context, workspaceID, externalID string) (customerID, linkID string, err error) {
	if db.Pool == nil {
		return "", "", errors.New("database unavailable")
	}
	externalID = strings.TrimSpace(externalID)
	if workspaceID == "" || externalID == "" {
		return "", "", pgx.ErrNoRows
	}
	err = db.Pool.QueryRow(ctx, `
		SELECT id::text, COALESCE(link_id::text, '')
		  FROM (
			SELECT c.id, c.link_id, 0 AS priority
			  FROM identities i
			  JOIN customers c ON c.id = i.customer_id AND c.workspace_id = i.workspace_id
			 WHERE i.workspace_id = $1 AND i.type = 'external_id' AND i.value = $2
			UNION ALL
			SELECT c.id, c.link_id, 1 AS priority
			  FROM customers c
			 WHERE c.workspace_id = $1 AND c.external_id = $2
		  ) matches
		 ORDER BY priority
		 LIMIT 1
	`, workspaceID, externalID).Scan(&customerID, &linkID)
	return customerID, linkID, err
}
