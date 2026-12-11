package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
)

type analyticsFilterCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
}

type analyticsFilterGroup struct {
	Type    string                     `json:"type"`
	Filters []analyticsFilterCondition `json:"filters"`
}

type analyticsScope struct {
	From  string
	Where string
	Args  []any
}

func buildAnalyticsScope(codes []string, since time.Time, r *http.Request) analyticsScope {
	scope := analyticsScope{
		From: `analytics_events ae
			JOIN links l ON l.short_code = ae.short_code
			LEFT JOIN domains d ON d.id = l.domain_id
			LEFT JOIN link_tags lt ON lt.link_id = l.id
			LEFT JOIN tags t ON t.id = lt.tag_id
			LEFT JOIN campaign_links cl ON cl.link_id = l.id
			-- deleted_at: deleted campaigns used to keep appearing in the analytics
			-- campaign comparison, because nothing here excluded them.
			LEFT JOIN campaigns c ON c.id = cl.campaign_id AND c.deleted_at IS NULL`,
		Args: []any{codes, since},
	}
	parts := []string{"ae.short_code = ANY($1)", "ae.created_at >= $2", "ae.is_bot = false"}
	q := r.URL.Query()
	addListFilter := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		for i := range values {
			values[i] = strings.ToLower(strings.TrimSpace(values[i]))
		}
		scope.Args = append(scope.Args, values)
		parts = append(parts, fmt.Sprintf("LOWER(COALESCE(%s, '')) = ANY($%d)", column, len(scope.Args)))
	}
	addListFilter("ae.country", queryListValues(q, "countries", "country"))
	addListFilter("ae.device", queryListValues(q, "devices", "device"))
	addListFilter("d.domain", queryListValues(q, "domains", "domain"))
	addListFilter("COALESCE(c.name, l.utm_campaign)", queryListValues(q, "campaigns", "campaign"))
	addListFilter("t.name", queryListValues(q, "tags", "tag"))
	if refs := queryListValues(q, "referrerType", "referrer_type", "referrers"); len(refs) > 0 {
		refParts := []string{}
		for _, ref := range refs {
			switch strings.ToLower(strings.TrimSpace(ref)) {
			case "social":
				refParts = append(refParts, analytics.SocialReferrerSQL("ae.referer"))
			case "search":
				refParts = append(refParts, "(ae.referer ILIKE '%google.%' OR ae.referer ILIKE '%bing.%' OR ae.referer ILIKE '%duckduckgo.%' OR ae.referer ILIKE '%yahoo.%')")
			case "direct":
				refParts = append(refParts, "COALESCE(ae.referer, '') = ''")
			case "email":
				refParts = append(refParts, "(ae.referer ILIKE '%mail%' OR l.utm_medium ILIKE 'email')")
			}
		}
		if len(refParts) > 0 {
			parts = append(parts, "("+strings.Join(refParts, " OR ")+")")
		}
	}
	if raw := strings.TrimSpace(q.Get("filters")); raw != "" {
		var groups []analyticsFilterGroup
		if json.Unmarshal([]byte(raw), &groups) == nil {
			for _, group := range groups {
				groupSQL := []string{}
				for _, filter := range group.Filters {
					if sql := analyticsFilterSQL(&scope, filter); sql != "" {
						groupSQL = append(groupSQL, sql)
					}
				}
				if len(groupSQL) > 0 {
					joiner := " AND "
					if strings.EqualFold(group.Type, "OR") {
						joiner = " OR "
					}
					parts = append(parts, "("+strings.Join(groupSQL, joiner)+")")
				}
			}
		}
	}
	scope.Where = strings.Join(parts, " AND ")
	return scope
}

func queryListValues(q url.Values, keys ...string) []string {
	out := []string{}
	for _, key := range keys {
		for _, raw := range q[key] {
			for _, part := range strings.Split(raw, ",") {
				if v := strings.TrimSpace(part); v != "" {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

func analyticsFilterSQL(scope *analyticsScope, filter analyticsFilterCondition) string {
	columns := map[string]string{
		"country":     "ae.country",
		"device":      "ae.device",
		"browser":     "ae.browser",
		"os":          "ae.os",
		"referrer":    "ae.referer",
		"is_bot":      "ae.is_bot",
		"click_count": "l.click_count",
		"created_at":  "ae.created_at",
		"language":    "ae.language",
	}
	column, ok := columns[strings.ToLower(strings.TrimSpace(filter.Field))]
	if !ok {
		return ""
	}
	op := strings.ToLower(strings.TrimSpace(filter.Operator))
	value := fmt.Sprintf("%v", filter.Value)
	if strings.TrimSpace(value) == "" {
		return ""
	}
	addArg := func(v any) string {
		scope.Args = append(scope.Args, v)
		return fmt.Sprintf("$%d", len(scope.Args))
	}
	switch op {
	case "eq":
		p := addArg(value)
		if column == "ae.is_bot" {
			return fmt.Sprintf("%s = %s::boolean", column, p)
		}
		return fmt.Sprintf("LOWER(COALESCE(%s::text, '')) = LOWER(%s)", column, p)
	case "neq":
		p := addArg(value)
		return fmt.Sprintf("LOWER(COALESCE(%s::text, '')) != LOWER(%s)", column, p)
	case "contains":
		p := addArg("%" + value + "%")
		return fmt.Sprintf("%s::text ILIKE %s", column, p)
	case "starts_with":
		p := addArg(value + "%")
		return fmt.Sprintf("%s::text ILIKE %s", column, p)
	case "in":
		values := queryListValues(url.Values{"v": []string{value}}, "v")
		if len(values) == 0 {
			return ""
		}
		for i := range values {
			values[i] = strings.ToLower(values[i])
		}
		p := addArg(values)
		return fmt.Sprintf("LOWER(COALESCE(%s::text, '')) = ANY(%s)", column, p)
	case "gt", "gte", "lt", "lte":
		ops := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<="}
		p := addArg(value)
		return fmt.Sprintf("%s %s %s", column, ops[op], p)
	default:
		return ""
	}
}
