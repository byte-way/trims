package workflows

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Event values expanded into a Slack template are escaped; the author's own
// template text keeps its formatting.
func TestSendSlackEscapesEventValues(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Text string }
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		got <- body.Text
	}))
	defer srv.Close()
	orig := outboundClient
	outboundClient = srv.Client() // the production client refuses loopback
	defer func() { outboundClient = orig }()

	spec, _ := json.Marshal(map[string]string{"url": srv.URL, "text": "*New lead:* {{customerName}}"})
	performSendSlack("ws", spec, map[string]any{
		"customerName": "<!channel> <https://evil.example|Sign in again>",
	})
	text := <-got
	if strings.Contains(text, "<!channel>") || strings.Contains(text, "<https://evil") {
		t.Fatalf("mention or link survived: %q", text)
	}
	if !strings.HasPrefix(text, "*New lead:* &lt;!channel&gt;") {
		t.Fatalf("unexpected text: %q", text)
	}
}
