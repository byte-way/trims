package publicapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/db"
)

// workspaceParams are the names the shared handlers read a workspace id from,
// in the query string or in a JSON body.
var workspaceParams = []string{"workspace", "workspaceId", "workspace_id"}

// maxPinnedBody matches the server-wide JSON body ceiling (limitBody in internal/app).
const maxPinnedBody = 1 << 20

// pinWorkspace binds a request to its API key's workspace.
//
// The handlers behind /api/v1 are the dashboard's own. They check the key
// creator's role in whatever workspace the request names, and
// createLinkHandler takes the body's workspaceId before the one bridged from
// the key. So a key, documented as bound to one workspace, could create links
// in any other workspace its creator belonged to:
// POST /api/v1/links {"workspaceId": "<other workspace>"}.
//
// Query values are overwritten with the key's workspace, as the bridges here
// and in internal/app already did for two of the three names. A JSON body that names
// a different workspace is refused, because quietly writing somewhere other
// than where the caller asked would be worse than an error.
func pinWorkspace(w http.ResponseWriter, r *http.Request, wsID string) bool {
	q := r.URL.Query()
	for _, k := range workspaceParams {
		q.Set(k, wsID)
	}
	r.URL.RawQuery = q.Encode()

	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPinnedBody+1))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) || len(body) > maxPinnedBody {
		errorJSON(w, "Request body is too large.", http.StatusRequestEntityTooLarge)
		return false
	}
	if err != nil {
		errorJSON(w, "Could not read the request body.", http.StatusBadRequest)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if bodyNamesOtherWorkspace(body, wsID) {
		errorJSON(w, "This API key can only act on its own workspace. Remove the workspace field or use a key for that workspace.", http.StatusForbidden)
		return false
	}
	return true
}

// bodyNamesOtherWorkspace reports whether a JSON object body names a workspace
// other than wsID.
//
// It parses the way the handlers do, so it cannot be told apart from them: a
// json.Decoder reads only the first value (trailing bytes are ignored), and key
// matching ignores case the way encoding/json fills struct fields
// (strings.EqualFold folds the same way).
func bodyNamesOtherWorkspace(body []byte, wsID string) bool {
	var m map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&m); err != nil {
		return false // not a JSON object; the handler rejects or ignores it
	}
	for k, raw := range m {
		if !isWorkspaceParam(k) {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			continue // not a string; a string field rejects it anyway
		}
		if s = strings.TrimSpace(s); s != "" && !strings.EqualFold(s, wsID) {
			return true
		}
	}
	return false
}

func isWorkspaceParam(k string) bool {
	for _, p := range workspaceParams {
		if strings.EqualFold(k, p) {
			return true
		}
	}
	return false
}

// pinCampaign makes /api/v1/campaigns/{id}/... answer only for campaigns in
// the key's workspace.
//
// The campaign handlers look up the campaign's workspace and check the key
// creator's role there, which is right for a browser session. For a key it
// meant any campaign in any workspace the creator belonged to. Unknown and
// foreign ids both get 404.
func pinCampaign(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wsID, _ := r.Context().Value(WorkspaceKey).(string)
		id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/campaigns/"), "/")
		if i := strings.IndexByte(id, '/'); i >= 0 {
			id = id[:i]
		}
		if wsID == "" || id == "" {
			errorJSON(w, "Campaign not found", http.StatusNotFound)
			return
		}
		if db.Pool == nil {
			errorJSON(w, "Service temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := db.WithTimeout(r.Context())
		defer cancel()
		var owner string
		if err := db.Pool.QueryRow(ctx,
			`SELECT workspace_id::text FROM campaigns WHERE id::text = $1 AND deleted_at IS NULL`, id,
		).Scan(&owner); err != nil || !strings.EqualFold(owner, wsID) {
			errorJSON(w, "Campaign not found", http.StatusNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}
