package events

// Per-receiver payload transforms.
//
// The dispatcher sends every event through `transform(receiver, event)` to
// build the body before signing. Each receiver expects a different shape:
//
//   - user / native:  the canonical Event JSON (id, type, workspaceId, ...).
//   - slack:          Block Kit blocks for posting to an incoming webhook.
//   - segment:        a Segment HTTP API "track" call.
//   - discord:        an embed-shaped POST.
//   - zapier / make:  the canonical event, since Zaps map fields directly.
//
// Mirrors the design split in Dub's `lib/integrations/{slack,segment}/transform.ts`.

import (
	"fmt"
	"strings"
)

// transform builds the wire body for a given receiver.
func transform(receiver Receiver, event Event) ([]byte, error) {
	switch receiver {
	case ReceiverSlack:
		return transformForSlack(event), nil
	case ReceiverDiscord:
		return transformForDiscord(event), nil
	case ReceiverSegment:
		return transformForSegment(event), nil
	case ReceiverZapier, ReceiverMake, ReceiverUser, "":
		fallthrough
	default:
		return mustJSON(event), nil
	}
}

// Slack

// transformForSlack produces a Block Kit message for Slack incoming webhooks.
// Templates per event type so each notification has the right title and fields.
func transformForSlack(event Event) []byte {
	header, fields := slackTemplateForEvent(event)

	blocks := []map[string]any{
		{
			"type": "section",
			"text": map[string]any{
				"type": "mrkdwn",
				"text": "*" + header + "*",
			},
		},
	}
	if len(fields) > 0 {
		blocks = append(blocks, map[string]any{
			"type":   "section",
			"fields": fields,
		})
	}
	blocks = append(blocks, map[string]any{
		"type": "context",
		"elements": []map[string]any{
			{
				"type": "mrkdwn",
				"text": fmt.Sprintf("Trims · %s · %s", event.Type, event.Timestamp.Format("Jan 2, 15:04 MST")),
			},
		},
	})

	return mustJSON(map[string]any{"blocks": blocks})
}

// slackEscape applies Slack's escaping (& < >) to text that did not come from
// TRIMS: link destinations, and lead names and emails that a customer's own
// sign-up form collects from strangers. In mrkdwn Slack reads <!channel>,
// <@U...> and <https://x|label>, so a lead named
// "<!channel> <https://evil.example|Your session expired>" pinged the channel
// with a disguised phishing link.
var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// clip keeps a value under a receiver's field limit (Slack 2000, Discord 1024
// characters); an oversized field is rejected and counts toward auto-disable.
func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

func slackTemplateForEvent(event Event) (string, []map[string]any) {
	d := event.Data
	// field renders untrusted text; linkField renders a short link as a link.
	field := func(label, value string) map[string]any {
		return map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*%s*\n%s", label, slackEscape(clip(value, 1900))),
		}
	}
	linkField := func(label, u string) map[string]any {
		e := slackEscape(clip(u, 900))
		return map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*%s*\n<%s|%s>", label, e, e),
		}
	}

	switch event.Type {
	case "link.created", "link.updated", "link.deleted":
		short := stringValue(d, "shortUrl", "shortLink")
		dest := stringValue(d, "url", "destinationUrl")
		var fields []map[string]any
		if short != "" {
			fields = append(fields, linkField("Short link", short))
		}
		if dest != "" {
			fields = append(fields, field("Destination", dest))
		}
		return slackHeader(event.Type), fields
	case "link.clicked":
		short := stringValue(d, "shortUrl", "shortLink")
		country := stringValue(d, "country")
		referer := stringValue(d, "referer")
		var fields []map[string]any
		if short != "" {
			fields = append(fields, linkField("Short link", short))
		}
		if country != "" {
			fields = append(fields, field("Country", country))
		}
		if referer != "" {
			fields = append(fields, field("Referer", referer))
		}
		return "Someone clicked your short link :eyes:", fields
	case "lead.created":
		name := stringValue(d, "customerName", "name")
		email := stringValue(d, "customerEmail", "email")
		evt := stringValue(d, "eventName")
		var fields []map[string]any
		if name != "" {
			label := name
			if email != "" {
				label = name + " (" + email + ")"
			}
			fields = append(fields, field("Customer", label))
		} else if email != "" {
			fields = append(fields, field("Email", email))
		}
		if evt != "" {
			fields = append(fields, field("Event", evt))
		}
		return "New lead created :tada:", fields
	case "sale.created":
		amount := numberValue(d, "amount")
		currency := strings.ToUpper(stringValue(d, "currency"))
		if currency == "" {
			currency = "USD"
		}
		name := stringValue(d, "customerName", "name")
		var fields []map[string]any
		if amount > 0 {
			fields = append(fields, field("Amount", fmt.Sprintf("%.2f %s", float64(amount)/100.0, currency)))
		}
		if name != "" {
			fields = append(fields, field("Customer", name))
		}
		return "New sale recorded :moneybag:", fields
	default:
		return "Trims event: " + event.Type, nil
	}
}

func slackHeader(eventType string) string {
	switch eventType {
	case "link.created":
		return "New short link created :link:"
	case "link.updated":
		return "Short link updated :pencil2:"
	case "link.deleted":
		return "Short link deleted :wastebasket:"
	default:
		return "Trims · " + eventType
	}
}

// Discord

// discordEscape backslash-escapes Discord markdown in untrusted text, so a
// lead name cannot render as a masked link ([text](url)) or other formatting
// inside the embed.
var discordEscape = strings.NewReplacer(
	`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`,
	">", `\>`, "[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`, "#", `\#`,
).Replace

// transformForDiscord produces the Discord webhook embed shape.
func transformForDiscord(event Event) []byte {
	d := event.Data
	text := func(v string) string { return discordEscape(clip(v, 900)) }

	embed := map[string]any{
		"title":       discordTitle(event.Type),
		"description": text(stringValue(d, "shortUrl", "shortLink")),
		"color":       0x6366F1, // Trims brand indigo
		"timestamp":   event.Timestamp.Format("2006-01-02T15:04:05Z"),
	}

	switch event.Type {
	case "link.clicked":
		embed["fields"] = []map[string]any{
			{"name": "Country", "value": text(fallback(stringValue(d, "country"), "Unknown")), "inline": true},
			{"name": "Referer", "value": text(fallback(stringValue(d, "referer"), "(direct)")), "inline": true},
		}
	case "lead.created":
		embed["fields"] = []map[string]any{
			{"name": "Customer", "value": text(fallback(stringValue(d, "customerName", "name"), "Unknown")), "inline": true},
			{"name": "Email", "value": text(fallback(stringValue(d, "customerEmail", "email"), "(none)")), "inline": true},
		}
	case "sale.created":
		amount := numberValue(d, "amount")
		currency := strings.ToUpper(stringValue(d, "currency"))
		if currency == "" {
			currency = "USD"
		}
		embed["fields"] = []map[string]any{
			{"name": "Amount", "value": text(fmt.Sprintf("%.2f %s", float64(amount)/100.0, currency)), "inline": true},
			{"name": "Customer", "value": text(fallback(stringValue(d, "customerName", "name"), "Unknown")), "inline": true},
		}
	}

	return mustJSON(map[string]any{
		"username": "Trims",
		"embeds":   []map[string]any{embed},
		// Never ping anyone, whatever the text contains.
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
}

func discordTitle(eventType string) string {
	switch eventType {
	case "link.created":
		return "🔗 New short link"
	case "link.clicked":
		return "👀 Link clicked"
	case "lead.created":
		return "🎉 New lead"
	case "sale.created":
		return "💰 New sale"
	default:
		return "Trims · " + eventType
	}
}

// Segment

// transformForSegment produces a Segment HTTP API "track" payload. The body is
// later POSTed with HTTP Basic auth where the username is the workspace's write
// key and the password is empty.
func transformForSegment(event Event) []byte {
	d := event.Data

	properties := map[string]any{
		"event":       event.Type,
		"workspaceId": event.WorkspaceID,
		"data":        d,
	}

	identifier := stringValue(d, "customerExternalId", "externalId", "customerId", "linkId")
	if identifier == "" {
		identifier = event.ID
	}

	body := map[string]any{
		"event":      humaniseEvent(event.Type),
		"userId":     identifier,
		"timestamp":  event.Timestamp.Format("2006-01-02T15:04:05.000Z"),
		"properties": properties,
		"context": map[string]any{
			"library": map[string]string{"name": "trims", "version": "1.0.0"},
		},
	}
	return mustJSON(body)
}

// humaniseEvent turns an event type such as "link.clicked" into "Link Clicked".
func humaniseEvent(t string) string {
	words := strings.Fields(strings.ReplaceAll(t, ".", " "))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

func stringValue(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func numberValue(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case int:
		return int64(n)
	case int32:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

func fallback(v, alt string) string {
	if v == "" {
		return alt
	}
	return v
}
