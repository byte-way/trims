package app

// Campaign handlers. A campaign groups links:
//
//   - its UTM tags are added at redirect time (campaigns_core.go), so edits
//     reach links that already exist;
//   - pausing or ending it changes what every member link does on a click
//     (inactive_behavior and fallback_url);
//   - one ?days= window drives every number, and human clicks are the headline;
//   - revenue is kept per currency, and ROI is shown only when it compares;
//   - deleting it re-owns its links and drops the memberships;
//   - campaigns can have one level of parents, and /api/v1/campaigns exposes
//     them (see publicapi.RegisterCampaigns).

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

var campaignStatuses = map[string]bool{"active": true, "paused": true, "ended": true, "scheduled": true}

var currencyCodeRE = regexp.MustCompile(`^[a-z]{3}$`)

// campaignInput is the body of a create or an edit. Pointers distinguish "not sent"
// from "sent empty", so an edit changes only what it names.
type campaignInput struct {
	WorkspaceID      string          `json:"workspace_id"`
	Name             *string         `json:"name"`
	Status           *string         `json:"status"`
	Description      *string         `json:"description"`
	UTMSource        *string         `json:"utm_source"`
	UTMMedium        *string         `json:"utm_medium"`
	UTMCampaign      *string         `json:"utm_campaign"`
	StartDate        *string         `json:"start_date"`
	EndDate          *string         `json:"end_date"`
	BudgetMinor      *int64          `json:"budget_minor"`
	BudgetCurrency   *string         `json:"budget_currency"`
	OwnerID          *string         `json:"owner_id"`
	ParentID         *string         `json:"parent_id"`
	InactiveBehavior *string         `json:"inactive_behavior"`
	FallbackURL      *string         `json:"fallback_url"`
	DefaultDomainID  *string         `json:"default_domain_id"`
	DefaultQRStyle   json.RawMessage `json:"default_qr_style"`
	LinkIDs          []string        `json:"link_ids"`
}

// campaignState is a campaign as stored, used to merge an edit before validating it.
type campaignState struct {
	WorkspaceID      string
	Name             string
	Status           string
	Description      string
	UTM              linkUTM
	StartDate        string
	EndDate          string
	BudgetMinor      int64
	BudgetCurrency   string
	OwnerID          string
	ParentID         string
	InactiveBehavior string
	FallbackURL      string
	DefaultDomainID  string
	DefaultQRStyle   json.RawMessage
	CreatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func loadCampaignState(ctx context.Context, campaignID string) (campaignState, error) {
	var s campaignState
	var start, end sql.NullTime
	var budget sql.NullInt64
	var qr []byte
	err := db.Pool.QueryRow(ctx, `
		SELECT workspace_id::text, name, status, COALESCE(description,''),
		       COALESCE(utm_source,''), COALESCE(utm_medium,''), COALESCE(utm_campaign,''),
		       start_date, end_date, budget_minor, COALESCE(budget_currency,''),
		       COALESCE(owner_id::text,''), COALESCE(parent_id::text,''),
		       inactive_behavior, COALESCE(fallback_url,''), COALESCE(default_domain_id::text,''),
		       default_qr_style, COALESCE(created_by::text,''), created_at, updated_at
		  FROM campaigns WHERE id = $1 AND deleted_at IS NULL`, campaignID).
		Scan(&s.WorkspaceID, &s.Name, &s.Status, &s.Description,
			&s.UTM.Source, &s.UTM.Medium, &s.UTM.Campaign,
			&start, &end, &budget, &s.BudgetCurrency,
			&s.OwnerID, &s.ParentID,
			&s.InactiveBehavior, &s.FallbackURL, &s.DefaultDomainID,
			&qr, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	if start.Valid {
		s.StartDate = start.Time.Format("2006-01-02")
	}
	if end.Valid {
		s.EndDate = end.Time.Format("2006-01-02")
	}
	if budget.Valid {
		s.BudgetMinor = budget.Int64
	}
	if len(qr) > 0 {
		s.DefaultQRStyle = json.RawMessage(qr)
	}
	return s, nil
}

// mergeCampaign overlays an input on a state. Every value is trimmed here, once.
func mergeCampaign(s campaignState, in campaignInput) campaignState {
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = strings.TrimSpace(*src)
		}
	}
	set(&s.Name, in.Name)
	set(&s.Status, in.Status)
	set(&s.Description, in.Description)
	set(&s.UTM.Source, in.UTMSource)
	set(&s.UTM.Medium, in.UTMMedium)
	set(&s.UTM.Campaign, in.UTMCampaign)
	set(&s.StartDate, in.StartDate)
	set(&s.EndDate, in.EndDate)
	set(&s.OwnerID, in.OwnerID)
	set(&s.ParentID, in.ParentID)
	set(&s.InactiveBehavior, in.InactiveBehavior)
	set(&s.FallbackURL, in.FallbackURL)
	set(&s.DefaultDomainID, in.DefaultDomainID)
	if in.BudgetMinor != nil {
		s.BudgetMinor = *in.BudgetMinor
	}
	if in.BudgetCurrency != nil {
		s.BudgetCurrency = strings.ToLower(strings.TrimSpace(*in.BudgetCurrency))
	}
	if in.DefaultQRStyle != nil {
		s.DefaultQRStyle = in.DefaultQRStyle
	}
	return s
}

// validateCampaign checks a campaign as it will be after a create or an edit.
//
// campaignID is "" on create. It normalises FallbackURL to its validated form.
func validateCampaign(ctx context.Context, campaignID string, s *campaignState) error {
	if s.Name == "" {
		return errors.New("Campaign name is required")
	}
	if len(s.Name) > 200 {
		return errors.New("Campaign name must be 200 characters or fewer")
	}
	if len(s.Description) > 2000 {
		return errors.New("Description must be 2000 characters or fewer")
	}
	if !campaignStatuses[s.Status] {
		return errors.New("Invalid status (allowed: active, paused, ended, scheduled)")
	}
	if err := validateCampaignDates(s.StartDate, s.EndDate); err != nil {
		return err
	}
	if s.BudgetMinor < 0 {
		return errors.New("Budget cannot be negative")
	}
	if s.BudgetCurrency != "" && !currencyCodeRE.MatchString(s.BudgetCurrency) {
		return errors.New("Budget currency must be a three-letter code such as usd")
	}

	if s.InactiveBehavior == "" {
		s.InactiveBehavior = inactiveKeep
	}
	switch s.InactiveBehavior {
	case inactiveKeep:
	case inactiveFallback:
		if s.FallbackURL == "" {
			return errors.New("Add a fallback URL, or keep links redirecting while the campaign is inactive")
		}
	default:
		return errors.New("inactive_behavior must be keep or fallback")
	}
	if s.FallbackURL != "" {
		validated, err := validateRedirectURLForCreate(ctx, s.FallbackURL)
		if err != nil {
			return fmt.Errorf("Fallback URL: %s", err.Error())
		}
		s.FallbackURL = validated
	}

	if s.OwnerID != "" {
		_, isMember, err := effectiveWorkspaceRole(ctx, s.WorkspaceID, s.OwnerID)
		if err != nil {
			return errors.New("Couldn't verify the campaign owner")
		}
		if !isMember {
			return errors.New("The campaign owner must be a member of this workspace")
		}
	}

	if s.ParentID != "" {
		if s.ParentID == campaignID {
			return errors.New("A campaign can't be its own parent")
		}
		var parentWS, grandparent string
		err := db.Pool.QueryRow(ctx,
			`SELECT workspace_id::text, COALESCE(parent_id::text,'') FROM campaigns WHERE id = $1 AND deleted_at IS NULL`,
			s.ParentID).Scan(&parentWS, &grandparent)
		if err != nil || parentWS != s.WorkspaceID {
			return errors.New("Parent campaign not found in this workspace")
		}
		// One level only. Deeper trees make every rollup ambiguous and are not what the
		// channel -> campaign structure people ask for needs.
		if grandparent != "" {
			return errors.New("The parent campaign is already inside another campaign. Only one level of nesting is supported.")
		}
		if campaignID != "" {
			var children int
			_ = db.Pool.QueryRow(ctx,
				`SELECT COUNT(*) FROM campaigns WHERE parent_id = $1 AND deleted_at IS NULL`, campaignID).Scan(&children)
			if children > 0 {
				return errors.New("This campaign contains other campaigns, so it can't be placed inside one")
			}
		}
	}

	if s.DefaultDomainID != "" {
		ok, err := domainInWorkspace(ctx, s.DefaultDomainID, s.WorkspaceID)
		if err != nil || !ok {
			return errors.New("Default domain not found in this workspace")
		}
	}

	if len(s.DefaultQRStyle) > 0 && string(s.DefaultQRStyle) != "null" {
		if len(s.DefaultQRStyle) > 8192 {
			return errors.New("Default QR style is too large")
		}
		var obj map[string]any
		if err := json.Unmarshal(s.DefaultQRStyle, &obj); err != nil {
			return errors.New("Default QR style must be a JSON object")
		}
	}

	// Required fields are enforced for campaigns: a campaign is exactly where a
	// workspace's naming convention is meant to be honoured.
	return validateUTMValues(ctx, s.WorkspaceID, s.UTM.Source, s.UTM.Medium, s.UTM.Campaign, true)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func qrStyleArg(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return []byte(raw)
}

// /api/campaigns

func campaignsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	switch r.Method {
	case http.MethodPost:
		createCampaign(w, r)
	case http.MethodGet:
		listCampaigns(w, r)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func createCampaign(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	var in campaignInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if in.WorkspaceID == "" {
		in.WorkspaceID = strings.TrimSpace(r.URL.Query().Get("workspace"))
	}
	if in.WorkspaceID == "" {
		errorResponse(w, "workspace_id is required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, in.WorkspaceID, userID) {
		return
	}
	if len(in.LinkIDs) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf("You can attach up to %d links per request. Got %d.", MaxBulkLinks, len(in.LinkIDs)),
			http.StatusUnprocessableEntity)
		return
	}

	s := mergeCampaign(campaignState{WorkspaceID: in.WorkspaceID, Status: "active", InactiveBehavior: inactiveKeep}, in)
	// A new campaign is owned by its creator unless someone else is named.
	if s.OwnerID == "" {
		s.OwnerID = userID
	}
	if err := validateCampaign(ctx, "", &s); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	if err := validateCampaignSchedule(s.Status, s.StartDate, s.EndDate, time.Now()); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)

	var budget any
	if s.BudgetMinor > 0 {
		budget = s.BudgetMinor
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO campaigns (workspace_id, name, status, description, utm_source, utm_medium, utm_campaign,
		                       start_date, end_date, budget_minor, budget_currency, owner_id, parent_id,
		                       inactive_behavior, fallback_url, default_domain_id, default_qr_style,
		                       created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8,'')::date, NULLIF($9,'')::date, $10, $11,
		        NULLIF($12,'')::uuid, NULLIF($13,'')::uuid, $14, $15, NULLIF($16,'')::uuid, $17,
		        $18, NOW(), NOW())
		RETURNING id::text`,
		s.WorkspaceID, s.Name, s.Status, s.Description, s.UTM.Source, s.UTM.Medium, s.UTM.Campaign,
		s.StartDate, s.EndDate, budget, nullIfEmpty(s.BudgetCurrency), s.OwnerID, s.ParentID,
		s.InactiveBehavior, nullIfEmpty(s.FallbackURL), s.DefaultDomainID, qrStyleArg(s.DefaultQRStyle),
		userID).Scan(&id)
	if err != nil {
		logger.Error("create campaign", zap.Error(err))
		errorResponse(w, "Failed to create campaign", 500)
		return
	}
	if len(in.LinkIDs) > 0 {
		n, aerr := applyCampaignMembershipWith(ctx, tx, id, in.LinkIDs)
		if aerr != nil {
			logger.Error("campaign create: attach links", zap.Error(aerr))
			errorResponse(w, "Failed to attach links", 500)
			return
		}
		// A foreign or deleted id is reported rather than skipped.
		if n != int64(len(in.LinkIDs)) {
			errorResponse(w, "One or more links were not found in this workspace", 404)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to create campaign", 500)
		return
	}
	evictLinksCache(ctx, in.LinkIDs)
	recordActivity(ctx, s.WorkspaceID, userID, "campaign.created", fmt.Sprintf("Created campaign %s", s.Name), id)
	jsonResponse(w, map[string]any{"campaign": map[string]any{"id": id, "name": s.Name, "status": s.Status}}, 201)
}

// listCampaigns returns every campaign with its performance for the chosen window, so
// the list can be sorted by what matters.
func listCampaigns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	rng, _ := campaignRangeForRequest(r)

	rows, err := db.Pool.Query(ctx, `
		WITH camps AS (
			SELECT c.* FROM campaigns c WHERE c.workspace_id = $1 AND c.deleted_at IS NULL
		),
		members AS (
			SELECT cl.campaign_id, l.id AS link_id, l.short_code
			  FROM campaign_links cl
			  JOIN camps c ON c.id = cl.campaign_id
			  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		),
		clicks AS (
			SELECT m.campaign_id, COUNT(ae.id) AS human
			  FROM members m
			  JOIN analytics_events ae ON ae.short_code = m.short_code
			 WHERE ae.is_bot = false AND ae.created_at >= $2
			 GROUP BY m.campaign_id
		),
		money AS (
			SELECT m.campaign_id, se.currency, SUM(se.amount) AS amount, COUNT(*) AS sales
			  FROM (SELECT DISTINCT campaign_id, link_id FROM members) m
			  JOIN sale_events se ON se.link_id = m.link_id AND se.created_at >= $2
			 GROUP BY m.campaign_id, se.currency
		)
		SELECT c.id::text, c.name, c.status, COALESCE(c.description,''),
		       COALESCE(c.utm_source,''), COALESCE(c.utm_medium,''), COALESCE(c.utm_campaign,''),
		       c.start_date, c.end_date, c.created_at, c.updated_at,
		       COALESCE(c.parent_id::text,''), COALESCE(c.owner_id::text,''),
		       COALESCE(u.name, u.email, ''), c.inactive_behavior,
		       (SELECT COUNT(DISTINCT link_id) FROM members m WHERE m.campaign_id = c.id),
		       COALESCE((SELECT human FROM clicks k WHERE k.campaign_id = c.id), 0),
		       COALESCE((SELECT json_agg(json_build_object('currency', currency, 'amount', amount, 'sales', sales))
		                   FROM money mo WHERE mo.campaign_id = c.id), '[]'::json)
		  FROM camps c
		  LEFT JOIN users u ON u.id = c.owner_id
		 ORDER BY c.created_at DESC`, workspaceID, rng.Since)
	if err != nil {
		logger.Error("list campaigns", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	campaigns := []map[string]any{}
	for rows.Next() {
		var id, name, status, desc, src, med, camp, parentID, ownerID, ownerName, behavior string
		var start, end sql.NullTime
		var createdAt, updatedAt time.Time
		var linkCount, humanClicks int64
		var moneyJSON []byte
		if err := rows.Scan(&id, &name, &status, &desc, &src, &med, &camp, &start, &end, &createdAt, &updatedAt,
			&parentID, &ownerID, &ownerName, &behavior, &linkCount, &humanClicks, &moneyJSON); err != nil {
			continue
		}
		var totals []currencyTotal
		_ = json.Unmarshal(moneyJSON, &totals)
		var sales int64
		for _, t := range totals {
			sales += t.Sales
		}
		entry := map[string]any{
			"id": id, "name": name, "status": status, "description": desc,
			"utm_source": src, "utm_medium": med, "utm_campaign": camp,
			"created_at": createdAt, "updated_at": updatedAt,
			"link_count": linkCount, "human_clicks": humanClicks, "sales": sales,
			"parent_id": parentID, "owner_id": ownerID, "owner_name": ownerName,
			"inactive_behavior":   behavior,
			"revenue_by_currency": totals, "mixed_currency": len(totals) > 1,
		}
		if p, ok := primaryCurrency(totals); ok {
			entry["revenue"] = p.Amount
			entry["currency"] = p.Currency
		}
		if start.Valid {
			entry["start_date"] = start.Time.Format("2006-01-02")
		}
		if end.Valid {
			entry["end_date"] = end.Time.Format("2006-01-02")
		}
		campaigns = append(campaigns, entry)
	}
	jsonResponse(w, map[string]any{"campaigns": campaigns, "days": rng.Days}, 200)
}

// /api/campaigns/:id[/sub]

// campaignItemRouter dispatches every per-campaign route. Shared by the dashboard and
// the public API so the two cannot drift.
func campaignItemRouter(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/campaigns/"), "/api/campaigns/"), "/")
	switch r.Method {
	case http.MethodGet:
		campaignGetRouter(w, r, rest)
	case http.MethodPost:
		campaignAttachLinksHandler(w, r, rest)
	case http.MethodPatch:
		campaignPatchHandler(w, r, rest)
	case http.MethodDelete:
		if strings.HasSuffix(rest, "/links") || strings.Contains(rest, "/links/") {
			campaignDetachLinkHandler(w, r, rest)
		} else {
			campaignDeleteHandler(w, r, rest)
		}
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// campaignAccess resolves a campaign's workspace and authorises the caller for it.
func campaignAccess(w http.ResponseWriter, r *http.Request, campaignID string) (string, bool) {
	if !requireDB(w) {
		return "", false
	}
	if !looksLikeUUID(campaignID) {
		errorResponse(w, "Campaign not found", 404)
		return "", false
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	var workspaceID string
	if err := db.Pool.QueryRow(r.Context(),
		`SELECT workspace_id::text FROM campaigns WHERE id = $1 AND deleted_at IS NULL`, campaignID).Scan(&workspaceID); err != nil {
		errorResponse(w, "Campaign not found", 404)
		return "", false
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return "", false
	}
	return workspaceID, true
}

func campaignGetRouter(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	campaignID := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	workspaceID, ok := campaignAccess(w, r, campaignID)
	if !ok {
		return
	}
	// The history clamp reads ?workspace=, which the caller chooses. Pin it to the
	// campaign's own workspace so a free workspace's campaign cannot borrow the
	// history limit of another workspace named in the query.
	r = withAnalyticsWorkspace(r, workspaceID)
	switch sub {
	case "":
		campaignDetailHandler(w, r, campaignID)
	case "links":
		campaignLinksHandler(w, r, campaignID)
	case "analytics":
		campaignAnalyticsHandler(w, r, campaignID)
	case "activity":
		campaignActivityHandler(w, r, campaignID)
	case "export":
		campaignExportHandler(w, r, campaignID)
	default:
		errorResponse(w, "Not found", 404)
	}
}

func campaignPatchHandler(w http.ResponseWriter, r *http.Request, rest string) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	campaignID := strings.Split(rest, "/")[0]
	if _, ok := campaignAccess(w, r, campaignID); !ok {
		return
	}
	var in campaignInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	before, err := loadCampaignState(ctx, campaignID)
	if err != nil {
		errorResponse(w, "Campaign not found", 404)
		return
	}
	after := mergeCampaign(before, in)
	after.WorkspaceID = before.WorkspaceID // never movable between workspaces
	if err := validateCampaign(ctx, campaignID, &after); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// Only when the edit touches the schedule: renaming a campaign whose end date
	// passed an hour ago, before the worker has ended it, must still work.
	if before.Status != after.Status || before.StartDate != after.StartDate || before.EndDate != after.EndDate {
		if err := validateCampaignSchedule(after.Status, after.StartDate, after.EndDate, time.Now()); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
	}

	var budget any
	if after.BudgetMinor > 0 {
		budget = after.BudgetMinor
	}
	if _, err := db.Pool.Exec(ctx, `
		UPDATE campaigns SET
		    name = $2, status = $3, description = $4,
		    utm_source = $5, utm_medium = $6, utm_campaign = $7,
		    start_date = NULLIF($8,'')::date, end_date = NULLIF($9,'')::date,
		    budget_minor = $10, budget_currency = $11,
		    owner_id = NULLIF($12,'')::uuid, parent_id = NULLIF($13,'')::uuid,
		    inactive_behavior = $14, fallback_url = $15,
		    default_domain_id = NULLIF($16,'')::uuid, default_qr_style = $17,
		    updated_at = NOW()
		 WHERE id = $1`,
		campaignID, after.Name, after.Status, after.Description,
		after.UTM.Source, after.UTM.Medium, after.UTM.Campaign,
		after.StartDate, after.EndDate, budget, nullIfEmpty(after.BudgetCurrency),
		after.OwnerID, after.ParentID, after.InactiveBehavior, nullIfEmpty(after.FallbackURL),
		after.DefaultDomainID, qrStyleArg(after.DefaultQRStyle)); err != nil {
		logger.Error("update campaign", zap.String("campaign_id", campaignID), zap.Error(err))
		errorResponse(w, "Failed to update campaign", 500)
		return
	}

	utmChanged := before.UTM != after.UTM
	routingChanged := before.Status != after.Status || before.InactiveBehavior != after.InactiveBehavior ||
		before.FallbackURL != after.FallbackURL
	if utmChanged {
		if err := propagateCampaignUTMs(ctx, campaignID, before.UTM, after.UTM); err != nil {
			logger.Warn("propagate campaign utms", zap.String("campaign_id", campaignID), zap.Error(err))
		}
	}
	if utmChanged || routingChanged {
		evictLinksCache(ctx, campaignLinkIDs(ctx, campaignID))
	}

	for _, change := range describeCampaignChanges(before, after) {
		recordActivity(ctx, before.WorkspaceID, userID, "campaign.updated", change, campaignID)
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// describeCampaignChanges turns an edit into audit lines a person can read.
func describeCampaignChanges(before, after campaignState) []string {
	var out []string
	if before.Status != after.Status {
		out = append(out, fmt.Sprintf("Status changed from %s to %s", before.Status, after.Status))
	}
	if before.Name != after.Name {
		out = append(out, fmt.Sprintf("Renamed from %q to %q", before.Name, after.Name))
	}
	if before.UTM != after.UTM {
		out = append(out, fmt.Sprintf("UTMs changed to source=%s medium=%s campaign=%s",
			after.UTM.Source, after.UTM.Medium, after.UTM.Campaign))
	}
	if before.InactiveBehavior != after.InactiveBehavior || before.FallbackURL != after.FallbackURL {
		if after.InactiveBehavior == inactiveFallback {
			out = append(out, fmt.Sprintf("When inactive, links now go to %s", after.FallbackURL))
		} else {
			out = append(out, "When inactive, links now keep redirecting")
		}
	}
	if before.StartDate != after.StartDate || before.EndDate != after.EndDate {
		out = append(out, fmt.Sprintf("Schedule changed to %s - %s", dashIfEmpty(after.StartDate), dashIfEmpty(after.EndDate)))
	}
	if before.BudgetMinor != after.BudgetMinor || before.BudgetCurrency != after.BudgetCurrency {
		out = append(out, "Budget changed")
	}
	if before.OwnerID != after.OwnerID {
		out = append(out, "Owner changed")
	}
	if before.ParentID != after.ParentID {
		out = append(out, "Moved to a different parent campaign")
	}
	if before.Description != after.Description {
		out = append(out, "Description changed")
	}
	if before.DefaultDomainID != after.DefaultDomainID || !bytes.Equal(before.DefaultQRStyle, after.DefaultQRStyle) {
		out = append(out, "Link defaults changed")
	}
	return out
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// campaignDeleteHandler soft-deletes a campaign and releases its links and
// memberships. Ownership is "first campaign wins", so a link left pointing at a
// deleted campaign could never be owned by another one, and leftover memberships
// would keep the campaign in analytics.
func campaignDeleteHandler(w http.ResponseWriter, r *http.Request, rest string) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	campaignID := strings.Split(rest, "/")[0]
	workspaceID, ok := campaignAccess(w, r, campaignID)
	if !ok {
		return
	}
	var name string
	_ = db.Pool.QueryRow(ctx, `SELECT name FROM campaigns WHERE id = $1`, campaignID).Scan(&name)
	linkIDs := campaignLinkIDs(ctx, campaignID)

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)
	if err := reownLinksAway(ctx, tx, campaignID, nil); err != nil {
		logger.Error("delete campaign: reown links", zap.Error(err))
		errorResponse(w, "Failed to delete campaign", 500)
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM campaign_links WHERE campaign_id = $1`, campaignID); err != nil {
		errorResponse(w, "Failed to delete campaign", 500)
		return
	}
	// Children become top-level rather than pointing at a deleted parent.
	if _, err := tx.Exec(ctx, `UPDATE campaigns SET parent_id = NULL, updated_at = NOW() WHERE parent_id = $1`, campaignID); err != nil {
		errorResponse(w, "Failed to delete campaign", 500)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE campaigns SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, campaignID); err != nil {
		errorResponse(w, "Failed to delete campaign", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to delete campaign", 500)
		return
	}
	evictLinksCache(ctx, linkIDs)
	recordActivity(ctx, workspaceID, userID, "campaign.deleted", fmt.Sprintf("Deleted campaign %s", name), campaignID)
	jsonResponse(w, map[string]any{"success": true, "released_links": len(linkIDs)}, 200)
}

// Detail

func campaignDetailHandler(w http.ResponseWriter, r *http.Request, campaignID string) {
	ctx := r.Context()
	s, err := loadCampaignState(ctx, campaignID)
	if err != nil {
		errorResponse(w, "Campaign not found", 404)
		return
	}
	rng, _ := campaignRangeForRequest(r)

	var linkCount int64
	_ = db.Pool.QueryRow(ctx, `
		SELECT COUNT(DISTINCT cl.link_id) FROM campaign_links cl
		  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		 WHERE cl.campaign_id = $1`, campaignID).Scan(&linkCount)

	// All clicks and human clicks in one pass over the same window, so the two numbers
	// on screen are always comparable. links.click_count is lifetime and includes bots,
	// so it cannot sit beside a conversion rate computed on human clicks.
	var allClicks, humanClicks, uniqueVisitors int64
	_ = db.Pool.QueryRow(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE ae.is_bot = false),
		       COUNT(DISTINCT COALESCE(NULLIF(ae.session_id,''), ae.ip)) FILTER (WHERE ae.is_bot = false)
		  FROM campaign_links cl
		  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		  JOIN analytics_events ae ON ae.short_code = l.short_code
		 WHERE cl.campaign_id = $1 AND ae.created_at >= $2`, campaignID, rng.Since).
		Scan(&allClicks, &humanClicks, &uniqueVisitors)

	totals := campaignRevenueByCurrency(ctx, campaignID, rng.Since)
	var leads, customers, sales int64
	_ = db.Pool.QueryRow(ctx, `
		WITH camp_links AS (SELECT DISTINCT link_id FROM campaign_links WHERE campaign_id = $1)
		SELECT (SELECT COUNT(*) FROM lead_events le WHERE le.link_id IN (SELECT link_id FROM camp_links) AND le.created_at >= $2),
		       (SELECT COUNT(DISTINCT se.customer_id) FROM sale_events se WHERE se.link_id IN (SELECT link_id FROM camp_links) AND se.created_at >= $2)`,
		campaignID, rng.Since).Scan(&leads, &customers)
	for _, t := range totals {
		sales += t.Sales
	}
	primary, hasRevenue := primaryCurrency(totals)

	resp := map[string]any{
		"id": campaignID, "name": s.Name, "status": s.Status, "description": s.Description,
		"utmSource": s.UTM.Source, "utmMedium": s.UTM.Medium, "utmCampaign": s.UTM.Campaign,
		"createdAt": s.CreatedAt.UTC().Format(time.RFC3339), "updatedAt": s.UpdatedAt.UTC().Format(time.RFC3339),
		"days":        rng.Days,
		"totalClicks": allClicks, "humanClicks": humanClicks, "botClicks": allClicks - humanClicks,
		"uniqueVisitors": uniqueVisitors, "linkCount": linkCount,
		"leads": leads, "sales": sales, "customers": customers,
		"revenueByCurrency": totals, "mixedCurrency": len(totals) > 1,
		"inactiveBehavior": s.InactiveBehavior, "fallbackUrl": s.FallbackURL,
		"defaultDomainId": s.DefaultDomainID,
	}
	if len(s.DefaultQRStyle) > 0 {
		resp["defaultQrStyle"] = s.DefaultQRStyle
	}
	if hasRevenue {
		resp["revenue"] = primary.Amount
		resp["currency"] = primary.Currency
	} else {
		resp["revenue"] = int64(0)
		resp["currency"] = strings.ToLower(orDefault(s.BudgetCurrency, "usd"))
	}
	if s.StartDate != "" {
		resp["startDate"] = s.StartDate
	}
	if s.EndDate != "" {
		resp["endDate"] = s.EndDate
	}
	if humanClicks > 0 {
		resp["conversionRate"] = float64(int64(float64(sales)/float64(humanClicks)*10000+0.5)) / 100
		if hasRevenue {
			resp["revenuePerClick"] = primary.Amount / humanClicks
		}
	}

	// Owner, parent and children, for the header and the hierarchy panel.
	if s.OwnerID != "" {
		var ownerName, ownerEmail string
		_ = db.Pool.QueryRow(ctx, `SELECT COALESCE(name,''), COALESCE(email,'') FROM users WHERE id = $1`, s.OwnerID).
			Scan(&ownerName, &ownerEmail)
		resp["owner"] = map[string]string{"id": s.OwnerID, "name": ownerName, "email": ownerEmail}
	}
	if s.ParentID != "" {
		var parentName string
		_ = db.Pool.QueryRow(ctx, `SELECT name FROM campaigns WHERE id = $1 AND deleted_at IS NULL`, s.ParentID).Scan(&parentName)
		resp["parent"] = map[string]string{"id": s.ParentID, "name": parentName}
	}
	children := []map[string]string{}
	if rows, err := db.Pool.Query(ctx,
		`SELECT id::text, name, status FROM campaigns WHERE parent_id = $1 AND deleted_at IS NULL ORDER BY created_at`, campaignID); err == nil {
		for rows.Next() {
			var id, name, status string
			if rows.Scan(&id, &name, &status) == nil {
				children = append(children, map[string]string{"id": id, "name": name, "status": status})
			}
		}
		rows.Close()
	}
	resp["children"] = children

	// Cost and return
	// Synced spend for the window wins; a typed budget is the fallback. campaignROI
	// refuses to produce a number when the comparison would be dishonest, and says why.
	spendByCurrency := map[string]int64{}
	if rows, err := db.Pool.Query(ctx, `
		SELECT LOWER(currency), COALESCE(SUM(spend_minor),0) FROM ad_spend
		 WHERE campaign_id = $1 AND spend_date >= $2::date GROUP BY LOWER(currency)`, campaignID, rng.Since); err == nil {
		for rows.Next() {
			var cur string
			var amt int64
			if rows.Scan(&cur, &amt) == nil {
				spendByCurrency[cur] = amt
			}
		}
		rows.Close()
	}
	var totalSpend int64
	spendCurrency := ""
	for cur, amt := range spendByCurrency {
		totalSpend += amt
		spendCurrency = cur
	}
	resp["adSpend"] = totalSpend
	if len(spendByCurrency) > 1 {
		resp["adSpendMixedCurrency"] = true
	}
	if s.BudgetMinor > 0 {
		resp["budget"] = s.BudgetMinor
		resp["budgetCurrency"] = orDefault(s.BudgetCurrency, primary.Currency)
	}

	var roi float64
	var roiOK bool
	var reason string
	revenueForROI := primary
	if !hasRevenue {
		revenueForROI = currencyTotal{Currency: ""}
	}
	switch {
	case len(spendByCurrency) > 1:
		reason = "Ad spend is in more than one currency, so it can't be compared with revenue."
	case totalSpend > 0:
		roi, roiOK, reason = campaignROI(revenueForROI, totalSpend, spendCurrency, false, rng)
		if roiOK {
			resp["costBasis"] = "synced"
		}
	case s.BudgetMinor > 0:
		roi, roiOK, reason = campaignROI(revenueForROI, s.BudgetMinor, orDefault(s.BudgetCurrency, primary.Currency), true, rng)
		if roiOK {
			resp["costBasis"] = "budget"
		}
	default:
		_, _, reason = campaignROI(revenueForROI, 0, "", false, rng)
	}
	if len(totals) > 1 && roiOK {
		// Revenue in the other currencies is real but excluded from ROI; say so rather
		// than let the figure read as covering everything.
		reason = fmt.Sprintf("Covers %s revenue only; sales in other currencies are excluded.", strings.ToUpper(primary.Currency))
	}
	if roiOK {
		resp["roiPercent"] = roi
		cost := totalSpend
		if resp["costBasis"] == "budget" {
			cost = s.BudgetMinor
		}
		if customers > 0 {
			resp["cac"] = cost / customers
		}
	}
	if reason != "" {
		resp["roiNote"] = reason
	}
	jsonResponse(w, resp, 200)
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func campaignRevenueByCurrency(ctx context.Context, campaignID string, since time.Time) []currencyTotal {
	totals := []currencyTotal{}
	rows, err := db.Pool.Query(ctx, `
		WITH camp_links AS (SELECT DISTINCT link_id FROM campaign_links WHERE campaign_id = $1)
		SELECT LOWER(se.currency), COALESCE(SUM(se.amount),0), COUNT(*), COUNT(DISTINCT se.customer_id)
		  FROM sale_events se
		 WHERE se.link_id IN (SELECT link_id FROM camp_links) AND se.created_at >= $2
		 GROUP BY LOWER(se.currency)
		 ORDER BY 2 DESC`, campaignID, since)
	if err != nil {
		return totals
	}
	defer rows.Close()
	for rows.Next() {
		var t currencyTotal
		if rows.Scan(&t.Currency, &t.Amount, &t.Sales, &t.Customers) == nil {
			totals = append(totals, t)
		}
	}
	return totals
}

// Links

// campaignLinkRows is one page of a campaign's links with per-link performance.
func campaignLinkRows(ctx context.Context, campaignID, search string, limit, offset int, rng campaignRange, currency string) ([]map[string]any, int64, error) {
	pattern := ""
	if s := strings.TrimSpace(search); s != "" {
		pattern = "%" + strings.ReplaceAll(strings.ReplaceAll(s, "%", `\%`), "_", `\_`) + "%"
	}
	var total int64
	// The workspace predicate drops memberships left behind when a link moved to
	// another workspace; they showed that workspace's link (title, destination,
	// revenue) in this campaign's list and export.
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM campaign_links cl JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		 WHERE cl.campaign_id = $1
		   AND l.workspace_id = (SELECT c.workspace_id FROM campaigns c WHERE c.id = cl.campaign_id)
		   AND ($2 = '' OR l.title ILIKE $2 OR l.alias ILIKE $2 OR l.original_url ILIKE $2)`,
		campaignID, pattern).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.Pool.Query(ctx, `
		WITH page AS (
			SELECT l.id, l.short_code, l.alias, COALESCE(l.domain_id::text,'') AS domain_id,
			       COALESCE(l.destination_url, l.original_url, '') AS dest, COALESCE(l.title,'') AS title,
			       l.click_count, COALESCE(l.archived,false) AS archived, l.created_at,
			       (l.password_hash IS NOT NULL AND l.password_hash <> '') AS has_pw,
			       COALESCE(l.utm_source,'') AS src, COALESCE(l.utm_medium,'') AS med, COALESCE(l.utm_campaign,'') AS camp
			  FROM campaign_links cl JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
			 WHERE cl.campaign_id = $1
			   AND l.workspace_id = (SELECT c.workspace_id FROM campaigns c WHERE c.id = cl.campaign_id)
			   AND ($2 = '' OR l.title ILIKE $2 OR l.alias ILIKE $2 OR l.original_url ILIKE $2)
			 ORDER BY l.click_count DESC, l.created_at DESC
			 LIMIT $3 OFFSET $4
		)
		SELECT p.id::text, p.short_code, p.alias, p.domain_id, p.dest, p.title, p.click_count, p.archived,
		       p.created_at, p.has_pw, p.src, p.med, p.camp,
		       (SELECT COUNT(*) FROM analytics_events ae WHERE ae.short_code = p.short_code AND ae.is_bot = false AND ae.created_at >= $5),
		       (SELECT COUNT(*) FROM sale_events se WHERE se.link_id = p.id AND se.created_at >= $5),
		       (SELECT COALESCE(SUM(se.amount),0) FROM sale_events se WHERE se.link_id = p.id AND se.created_at >= $5 AND LOWER(se.currency) = $6)
		  FROM page p
		 ORDER BY p.click_count DESC, p.created_at DESC`,
		campaignID, pattern, limit, offset, rng.Since, strings.ToLower(currency))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, sc, alias, domainID, dest, title, src, med, camp string
		var clicks, human, sales, revenue int64
		var archived, hasPw bool
		var createdAt time.Time
		if err := rows.Scan(&id, &sc, &alias, &domainID, &dest, &title, &clicks, &archived, &createdAt, &hasPw,
			&src, &med, &camp, &human, &sales, &revenue); err != nil {
			continue
		}
		slug := alias
		if slug == "" {
			slug = sc
		}
		out = append(out, map[string]any{
			"id": id, "shortCode": sc, "alias": alias,
			// The link's own domain. These were all built from the platform host, so a
			// link on a customer's domain was shown, and copied, with the wrong URL.
			"shortUrl":    shortURLWithDomain(ctx, domainID, slug),
			"originalUrl": dest, "destination": dest, "title": title,
			"clickCount": clicks, "humanClicks": human, "sales": sales, "revenue": revenue,
			"utmSource": src, "utmMedium": med, "utmCampaign": camp,
			"archived": archived, "hasPassword": hasPw,
			"createdAt": createdAt.UTC().Format(time.RFC3339),
		})
	}
	return out, total, nil
}

func campaignLinksHandler(w http.ResponseWriter, r *http.Request, campaignID string) {
	ctx := r.Context()
	q := r.URL.Query()
	limit := 50
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 200 {
		limit = n
	}
	offset := 0
	if n, err := strconv.Atoi(q.Get("offset")); err == nil && n >= 0 {
		offset = n
	}
	rng, _ := campaignRangeForRequest(r)
	primary, _ := primaryCurrency(campaignRevenueByCurrency(ctx, campaignID, rng.Since))
	links, total, err := campaignLinkRows(ctx, campaignID, q.Get("q"), limit, offset, rng, primary.Currency)
	if err != nil {
		logger.Error("campaign links", zap.String("campaign_id", campaignID), zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	jsonResponse(w, map[string]any{
		"links": links, "total": total, "limit": limit, "offset": offset,
		"currency": primary.Currency, "days": rng.Days,
	}, 200)
}

// campaignExportHandler streams every link's performance as CSV.
func campaignExportHandler(w http.ResponseWriter, r *http.Request, campaignID string) {
	ctx := r.Context()
	rng, _ := campaignRangeForRequest(r)
	primary, _ := primaryCurrency(campaignRevenueByCurrency(ctx, campaignID, rng.Since))
	var name string
	_ = db.Pool.QueryRow(ctx, `SELECT name FROM campaigns WHERE id = $1`, campaignID).Scan(&name)

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.csv"`, sanitizeFilename("campaign-"+name)))
	w.Header().Set("Cache-Control", "private, no-store")
	cur := strings.ToUpper(orDefault(primary.Currency, "usd"))
	fmt.Fprintf(w, "Short URL,Title,Destination,UTM source,UTM medium,UTM campaign,Human clicks,All-time clicks,Sales,Revenue (%s),Created\n", cur)
	for offset := 0; ; offset += 200 {
		rows, _, err := campaignLinkRows(ctx, campaignID, "", 200, offset, rng, primary.Currency)
		if err != nil || len(rows) == 0 {
			return
		}
		for _, row := range rows {
			// Revenue is in minor units; only 2-decimal currencies divide by 100
			// (JPY/KRW/CLP... have no minor unit).
			rev, _ := row["revenue"].(int64)
			fmt.Fprintf(w, "%s,%s,%s,%s,%s,%s,%d,%d,%d,%s,%s\n",
				csvEscape(fmt.Sprint(row["shortUrl"])), csvEscape(fmt.Sprint(row["title"])),
				csvEscape(fmt.Sprint(row["destination"])),
				csvEscape(fmt.Sprint(row["utmSource"])), csvEscape(fmt.Sprint(row["utmMedium"])), csvEscape(fmt.Sprint(row["utmCampaign"])),
				row["humanClicks"], row["clickCount"], row["sales"],
				formatMinorPlain(rev, primary.Currency), row["createdAt"])
		}
		if len(rows) < 200 {
			return
		}
	}
}

// Analytics

func campaignAnalyticsHandler(w http.ResponseWriter, r *http.Request, campaignID string) {
	ctx := r.Context()
	rng, rngLimited := campaignRangeForRequest(r)
	if rngLimited {
		w.Header().Set("X-Trims-History-Limited", "1")
	}
	primary, _ := primaryCurrency(campaignRevenueByCurrency(ctx, campaignID, rng.Since))

	timeseries := []map[string]any{}
	if rows, err := db.Pool.Query(ctx, `
		SELECT to_char(date_trunc('day', ae.created_at), 'YYYY-MM-DD'),
		       COUNT(*), COUNT(DISTINCT COALESCE(NULLIF(ae.session_id,''), ae.ip))
		  FROM campaign_links cl
		  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		  JOIN analytics_events ae ON ae.short_code = l.short_code
		 WHERE cl.campaign_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false
		 GROUP BY 1 ORDER BY 1`, campaignID, rng.Since); err == nil {
		for rows.Next() {
			var d string
			var clicks, uniq int64
			if rows.Scan(&d, &clicks, &uniq) == nil {
				timeseries = append(timeseries, map[string]any{"date": d, "clicks": clicks, "unique": uniq})
			}
		}
		rows.Close()
	}

	conversions := []map[string]any{}
	if rows, err := db.Pool.Query(ctx, `
		WITH camp_links AS (SELECT DISTINCT link_id FROM campaign_links WHERE campaign_id = $1)
		SELECT to_char(date_trunc('day', se.created_at), 'YYYY-MM-DD'), COUNT(*),
		       COALESCE(SUM(se.amount) FILTER (WHERE LOWER(se.currency) = $3), 0)
		  FROM sale_events se
		 WHERE se.link_id IN (SELECT link_id FROM camp_links) AND se.created_at >= $2
		 GROUP BY 1 ORDER BY 1`, campaignID, rng.Since, strings.ToLower(primary.Currency)); err == nil {
		for rows.Next() {
			var d string
			var sales, revenue int64
			if rows.Scan(&d, &sales, &revenue) == nil {
				conversions = append(conversions, map[string]any{"date": d, "sales": sales, "revenue": revenue})
			}
		}
		rows.Close()
	}

	breakdown := func(expr string) []map[string]any {
		out := []map[string]any{}
		q := fmt.Sprintf(`
			SELECT %s AS k, COUNT(*) FROM campaign_links cl
			  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
			  JOIN analytics_events ae ON ae.short_code = l.short_code
			 WHERE cl.campaign_id = $1 AND ae.created_at >= $2 AND ae.is_bot = false
			 GROUP BY 1 ORDER BY 2 DESC LIMIT 10`, expr)
		rows, err := db.Pool.Query(ctx, q, campaignID, rng.Since)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var v int64
			if rows.Scan(&k, &v) == nil {
				out = append(out, map[string]any{"label": k, "value": v})
			}
		}
		return out
	}

	links := []map[string]any{}
	if rows, err := db.Pool.Query(ctx, `
		SELECT COALESCE(NULLIF(l.title,''), l.alias, l.short_code), COUNT(ae.id)
		  FROM campaign_links cl
		  JOIN links l ON l.id = cl.link_id AND l.deleted_at IS NULL
		  LEFT JOIN analytics_events ae ON ae.short_code = l.short_code AND ae.is_bot = false AND ae.created_at >= $2
		 WHERE cl.campaign_id = $1
		 GROUP BY l.id, 1 ORDER BY 2 DESC LIMIT 20`, campaignID, rng.Since); err == nil {
		for rows.Next() {
			var label string
			var v int64
			if rows.Scan(&label, &v) == nil {
				links = append(links, map[string]any{"label": label, "value": v})
			}
		}
		rows.Close()
	}

	// Every expression below is a fixed string, never input.
	jsonResponse(w, map[string]any{
		"days":        rng.Days,
		"currency":    primary.Currency,
		"timeseries":  timeseries,
		"conversions": conversions,
		"links":       links,
		"countries":   breakdown(`COALESCE(NULLIF(ae.country,''), 'Unknown')`),
		"devices":     breakdown(`COALESCE(NULLIF(ae.device,''), 'Unknown')`),
		"referrers":   breakdown(referrerHostSQL("ae.referer")),
		"channels":    breakdown(`CASE WHEN ae.channel = 'qr' THEN 'QR scan' ELSE 'Link click' END`),
	}, 200)
}

// Activity

// campaignActivityHandler lists who changed what on a campaign. There was no record at
// all of who paused a campaign or changed its UTMs.
func campaignActivityHandler(w http.ResponseWriter, r *http.Request, campaignID string) {
	ctx := r.Context()
	items := []map[string]any{}
	rows, err := db.Pool.Query(ctx, `
		SELECT ae.id::text, ae.activity_type, ae.label, ae.created_at, COALESCE(u.name, u.email, '')
		  FROM activity_events ae
		  LEFT JOIN users u ON u.id = ae.user_id
		 WHERE ae.detail = $1 AND ae.activity_type LIKE 'campaign.%'
		 ORDER BY ae.created_at DESC LIMIT 100`, campaignID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, typ, label, who string
		var at time.Time
		if rows.Scan(&id, &typ, &label, &at, &who) == nil {
			items = append(items, map[string]any{"id": id, "type": typ, "label": label, "time": at, "actor": who})
		}
	}
	jsonResponse(w, map[string]any{"activity": items}, 200)
}

// Membership

func campaignAttachLinksHandler(w http.ResponseWriter, r *http.Request, rest string) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "links" {
		errorResponse(w, "Not found", 404)
		return
	}
	campaignID := parts[0]
	workspaceID, ok := campaignAccess(w, r, campaignID)
	if !ok {
		return
	}
	var req struct {
		LinkIDs []string `json:"link_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if len(req.LinkIDs) == 0 {
		errorResponse(w, "link_ids is required", 400)
		return
	}
	if len(req.LinkIDs) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf("You can attach up to %d links per request. Got %d.", MaxBulkLinks, len(req.LinkIDs)),
			http.StatusUnprocessableEntity)
		return
	}
	n, err := applyCampaignMembership(ctx, campaignID, req.LinkIDs)
	if err != nil {
		logger.Error("campaign attach links", zap.String("campaign_id", campaignID), zap.Error(err))
		errorResponse(w, "Failed to attach links", 500)
		return
	}
	if n > 0 {
		recordActivity(ctx, workspaceID, userID, "campaign.links_added", fmt.Sprintf("Added %d link%s", n, plural(n)), campaignID)
	}
	jsonResponse(w, map[string]any{"success": true, "attached": n}, 200)
}

// campaignDetachLinkHandler removes one link (/links/<id>) or several (/links with a
// link_ids body). A removed link that owned its revenue through this campaign is
// re-owned by its next campaign, or by none.
func campaignDetachLinkHandler(w http.ResponseWriter, r *http.Request, rest string) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "links" {
		errorResponse(w, "Not found", 404)
		return
	}
	campaignID := parts[0]
	workspaceID, ok := campaignAccess(w, r, campaignID)
	if !ok {
		return
	}
	var linkIDs []string
	if len(parts) >= 3 && parts[2] != "" {
		linkIDs = []string{parts[2]}
	} else {
		var req struct {
			LinkIDs []string `json:"link_ids"`
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err := json.Unmarshal(body, &req); err != nil || len(req.LinkIDs) == 0 {
			errorResponse(w, "link_ids is required", 400)
			return
		}
		linkIDs = req.LinkIDs
	}
	if len(linkIDs) > MaxBulkLinks {
		errorResponse(w, fmt.Sprintf("You can remove up to %d links per request.", MaxBulkLinks), http.StatusUnprocessableEntity)
		return
	}
	for _, id := range linkIDs {
		if !looksLikeUUID(id) {
			errorResponse(w, "Invalid link id", 400)
			return
		}
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM campaign_links WHERE campaign_id = $1 AND link_id = ANY($2::uuid[])`, campaignID, linkIDs)
	if err != nil {
		errorResponse(w, "Failed to remove links from campaign", 500)
		return
	}
	if err := reownLinksAway(ctx, tx, campaignID, linkIDs); err != nil {
		errorResponse(w, "Failed to remove links from campaign", 500)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		errorResponse(w, "Failed to remove links from campaign", 500)
		return
	}
	evictLinksCache(ctx, linkIDs)
	if n := tag.RowsAffected(); n > 0 {
		recordActivity(ctx, workspaceID, userID, "campaign.links_removed", fmt.Sprintf("Removed %d link%s", n, plural(n)), campaignID)
	}
	jsonResponse(w, map[string]any{"success": true, "removed": tag.RowsAffected()}, 200)
}

func plural(n int64) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Lifecycle worker

func campaignStatusWorker(ctx context.Context) error {
	if _, err := db.Pool.Exec(ctx, `UPDATE campaigns SET status = 'ended', updated_at = NOW() WHERE end_date IS NOT NULL AND end_date < CURRENT_DATE AND deleted_at IS NULL AND status IN ('active','scheduled')`); err != nil {
		return err
	}
	_, err := db.Pool.Exec(ctx, `UPDATE campaigns SET status = 'active', updated_at = NOW() WHERE start_date IS NOT NULL AND start_date <= CURRENT_DATE AND deleted_at IS NULL AND status = 'scheduled'`)
	return err
}

// UTM rules

// utmRulesHandler reads (any member) and replaces (admin and above) a workspace's UTM
// rules. Governance that any editor could rewrite would not govern anything.
func utmRulesHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	switch r.Method {
	case http.MethodGet:
		ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
		if ws == "" {
			errorResponse(w, "workspace parameter required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, ws, userID) {
			return
		}
		rules, err := loadUTMRules(ctx, ws)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		out := []utmRule{}
		for _, f := range utmFields {
			if rule, ok := rules[f]; ok {
				if rule.AllowedValues == nil {
					rule.AllowedValues = []string{}
				}
				out = append(out, rule)
			} else {
				out = append(out, utmRule{Field: f, AllowedValues: []string{}})
			}
		}
		jsonResponse(w, map[string]any{"rules": out}, 200)
	case http.MethodPut:
		var req struct {
			WorkspaceID string    `json:"workspace_id"`
			Rules       []utmRule `json:"rules"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if req.WorkspaceID == "" {
			errorResponse(w, "workspace_id is required", 400)
			return
		}
		if !requireWorkspaceRoleAtLeast(w, r, req.WorkspaceID, userID, "admin") {
			return
		}
		valid := map[string]bool{"utm_source": true, "utm_medium": true, "utm_campaign": true}
		for i := range req.Rules {
			rule := &req.Rules[i]
			if !valid[rule.Field] {
				errorResponse(w, fmt.Sprintf("Unknown UTM field %q", rule.Field), 400)
				return
			}
			if _, err := compileUTMPattern(rule.Pattern); err != nil {
				errorResponse(w, fmt.Sprintf("The %s pattern is not a valid regular expression", strings.TrimPrefix(rule.Field, "utm_")), 400)
				return
			}
			clean := []string{}
			seen := map[string]bool{}
			for _, v := range rule.AllowedValues {
				v = strings.TrimSpace(v)
				if v == "" || seen[strings.ToLower(v)] {
					continue
				}
				if len(v) > 100 {
					errorResponse(w, "Allowed values must be 100 characters or fewer", 400)
					return
				}
				seen[strings.ToLower(v)] = true
				clean = append(clean, v)
			}
			if len(clean) > 200 {
				errorResponse(w, "At most 200 allowed values per field", 400)
				return
			}
			rule.AllowedValues = clean
			rule.Pattern = strings.TrimSpace(rule.Pattern)
		}
		tx, err := db.Pool.Begin(ctx)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer tx.Rollback(ctx)
		for _, rule := range req.Rules {
			if rule.isEmpty() {
				if _, err := tx.Exec(ctx, `DELETE FROM utm_rules WHERE workspace_id = $1 AND field = $2`, req.WorkspaceID, rule.Field); err != nil {
					errorResponse(w, "Failed to save UTM rules", 500)
					return
				}
				continue
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO utm_rules (workspace_id, field, allowed_values, pattern, required, updated_by, updated_at)
				VALUES ($1, $2, $3, NULLIF($4,''), $5, $6, NOW())
				ON CONFLICT (workspace_id, field) DO UPDATE SET
				    allowed_values = EXCLUDED.allowed_values, pattern = EXCLUDED.pattern,
				    required = EXCLUDED.required, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
				req.WorkspaceID, rule.Field, rule.AllowedValues, rule.Pattern, rule.Required, userID); err != nil {
				errorResponse(w, "Failed to save UTM rules", 500)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			errorResponse(w, "Failed to save UTM rules", 500)
			return
		}
		recordActivity(ctx, req.WorkspaceID, userID, "workspace.utm_rules", "Updated UTM rules", req.WorkspaceID)
		jsonResponse(w, map[string]any{"success": true}, 200)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// Public API adapters

// publicCampaignsHandler adapts the collection route for API keys: the key's workspace
// is authoritative, and a create body cannot name a different one.
func publicCampaignsHandler(w http.ResponseWriter, r *http.Request) {
	wsID, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	if wsID == "" {
		errorResponse(w, "This API key is not attached to a workspace", 403)
		return
	}
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		m["workspace_id"] = wsID
		rewritten, _ := json.Marshal(m)
		r.Body = io.NopCloser(bytes.NewReader(rewritten))
	}
	// The list reads ?workspace=; for an API key it is always the key's own.
	q := r.URL.Query()
	q.Set("workspace", wsID)
	r.URL.RawQuery = q.Encode()
	campaignsHandler(w, r)
}

func publicCampaignItemHandler(w http.ResponseWriter, r *http.Request) {
	campaignItemRouter(w, r)
}
