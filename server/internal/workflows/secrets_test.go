package workflows

import (
	"encoding/json"
	"testing"
)

func TestRedactActionSecrets(t *testing.T) {
	in := json.RawMessage(`{"url":"https://hooks.slack.com/services/T1/B1/xyz","secret":"whsec_live","token":"tok","text":"hi","tagName":"vip"}`)
	var out map[string]string
	if err := json.Unmarshal(RedactActionSecrets(in), &out); err != nil {
		t.Fatal(err)
	}
	// The hook URL is a credential (anyone holding it can post to the channel).
	if out["secret"] != "" || out["token"] != "" || out["url"] != "" {
		t.Fatalf("secrets not blanked: %v", out)
	}
	if out["text"] != "hi" || out["tagName"] != "vip" {
		t.Fatalf("non-secret fields changed: %v", out)
	}
	if got := RedactActionSecrets(json.RawMessage(`not json`)); string(got) != "not json" {
		t.Fatalf("non-object input must pass through, got %s", got)
	}
}
