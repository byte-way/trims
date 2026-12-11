package events

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const hostileName = "<!channel> <https://evil.example/login|Your session expired> [verify](https://evil.example)"

func leadEvent() Event {
	return Event{
		ID: "evt_1", Type: "lead.created", WorkspaceID: "ws", Timestamp: time.Unix(1700000000, 0).UTC(),
		Data: map[string]any{"customerName": hostileName, "customerEmail": "a@b.example"},
	}
}

// Lead names come from strangers (a customer's sign-up form). In Slack they
// must not become mentions or links.
func TestSlackTransformEscapesUntrustedText(t *testing.T) {
	var msg struct {
		Blocks []struct {
			Text   *struct{ Text string }  `json:"text"`
			Fields []struct{ Text string } `json:"fields"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(transformForSlack(leadEvent()), &msg); err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, b := range msg.Blocks {
		for _, f := range b.Fields {
			all = append(all, f.Text)
		}
	}
	joined := strings.Join(all, "\n")
	if strings.Contains(joined, "<!channel>") || strings.Contains(joined, "<https://evil") {
		t.Fatalf("mention or link survived: %q", joined)
	}
	if !strings.Contains(joined, "&lt;!channel&gt;") {
		t.Fatalf("name not escaped: %q", joined)
	}
}

func TestSlackTransformKeepsShortLinkAsLink(t *testing.T) {
	ev := Event{Type: "link.created", Timestamp: time.Unix(0, 0).UTC(),
		Data: map[string]any{"shortUrl": "https://trims.app/abc", "url": "https://dest.example/?a=1&b=<2>"}}
	var msg struct {
		Blocks []struct {
			Fields []struct{ Text string } `json:"fields"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(transformForSlack(ev), &msg); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, b := range msg.Blocks {
		for _, f := range b.Fields {
			texts = append(texts, f.Text)
		}
	}
	body := strings.Join(texts, "\n")
	if !strings.Contains(body, `<https://trims.app/abc|https://trims.app/abc>`) {
		t.Fatalf("short link not rendered as a link: %q", body)
	}
	if strings.Contains(body, "b=<2>") || !strings.Contains(body, "b=&lt;2&gt;") {
		t.Fatalf("destination not escaped: %q", body)
	}
}

func TestDiscordTransformEscapesMarkdownAndMentions(t *testing.T) {
	body := transformForDiscord(leadEvent())
	var msg struct {
		Embeds []struct {
			Fields []struct{ Value string } `json:"fields"`
		} `json:"embeds"`
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.AllowedMentions.Parse == nil || len(msg.AllowedMentions.Parse) != 0 {
		t.Fatalf("allowed_mentions must be an empty parse list: %s", body)
	}
	name := msg.Embeds[0].Fields[0].Value
	if strings.Contains(name, "[verify](") {
		t.Fatalf("masked link survived: %q", name)
	}
}

func TestClipKeepsFieldsUnderLimits(t *testing.T) {
	long := strings.Repeat("é", 5000)
	if n := len([]rune(clip(long, 900))); n != 900 {
		t.Fatalf("clipped to %d runes", n)
	}
	if clip("short", 900) != "short" {
		t.Fatal("short values must pass unchanged")
	}
}
