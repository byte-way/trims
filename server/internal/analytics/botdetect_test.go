package analytics

import (
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/ipintel"
)

// newTestQueue builds only what enrich() touches. NewClickQueue starts workers, opens a
// Redis connection and can call log.Fatal on a missing salt in production, none of which
// belongs in a unit test of a pure classification path.
func newTestQueue() *ClickQueue {
	return &ClickQueue{
		ipSalt:   "test-salt",
		uaCache:  newLRUCache[string, uaResult](16, time.Minute),
		geoCache: newLRUCache[string, geoResult](16, time.Minute),
	}
}

const botUA = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
const humanUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

// is_bot answers "was this excluded from analytics". bot_detected answers "was this a bot".
// The per-link filtering toggle changes the first and must never change the second, or the
// classifier's verdict is lost and the traffic-quality panel reports human traffic that the
// device breakdown calls bots.
func TestBotFilterToggleDoesNotEraseDetection(t *testing.T) {
	q := newTestQueue()

	cases := []struct {
		name           string
		ua             string
		filterDisabled bool
		wantIsBot      bool
		wantDetected   bool
	}{
		{
			name:           "bot with filtering on is both flagged and detected",
			ua:             botUA,
			filterDisabled: false,
			wantIsBot:      true,
			wantDetected:   true,
		},
		{
			// The case that matters: with bot filtering off, is_bot is false but
			// bot_detected stays true, so the bot is still distinguishable from a human.
			name:           "bot with filtering off is detected but not flagged",
			ua:             botUA,
			filterDisabled: true,
			wantIsBot:      false,
			wantDetected:   true,
		},
		{
			name:           "human with filtering on is neither",
			ua:             humanUA,
			filterDisabled: false,
			wantIsBot:      false,
			wantDetected:   false,
		},
		{
			name:           "human with filtering off is neither",
			ua:             humanUA,
			filterDisabled: true,
			wantIsBot:      false,
			wantDetected:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := q.enrich(Click{
				ShortCode:         "abc123",
				IP:                "203.0.113.10",
				UserAgent:         tc.ua,
				BotFilterDisabled: tc.filterDisabled,
			}, ipintel.Verdict{})

			if got.IsBot != tc.wantIsBot {
				t.Errorf("IsBot = %v, want %v", got.IsBot, tc.wantIsBot)
			}
			if got.BotDetected != tc.wantDetected {
				t.Errorf("BotDetected = %v, want %v", got.BotDetected, tc.wantDetected)
			}
			// A flagged bot is always a detected bot. The reverse does not hold, and
			// that asymmetry is why there are two columns.
			if got.IsBot && !got.BotDetected {
				t.Error("IsBot without BotDetected: a filtered bot must also be a detected bot")
			}
		})
	}
}

// Detection must not leak into metrics that are defined over counted traffic.
//
// On a link with filtering off, an unfiltered bot is counted as human by every other query
// in the product. If click score or dark social switched to the detection flag, those two
// numbers would be computed over a different population than the click total they are
// presented against, and the page would disagree with itself in a new place.
func TestUnfilteredBotIsScoredAsCountedTraffic(t *testing.T) {
	q := newTestQueue()

	filtered := q.enrich(Click{
		ShortCode: "abc123", IP: "203.0.113.10", UserAgent: botUA,
		BotFilterDisabled: false,
	}, ipintel.Verdict{})

	unfiltered := q.enrich(Click{
		ShortCode: "abc123", IP: "203.0.113.11", UserAgent: botUA,
		BotFilterDisabled: true,
	}, ipintel.Verdict{})

	// A filtered bot takes the bot short-circuit, which is a hard 0.1.
	if filtered.ClickScore != 0.1 {
		t.Errorf("filtered bot ClickScore = %v, want the 0.1 bot short-circuit", filtered.ClickScore)
	}
	// An unfiltered one must not take that short-circuit, because it is contributing
	// to the human click total that the average score is presented against.
	//
	// It lands on the 0.5 neutral baseline rather than higher, and that is correct
	// rather than a near miss: the user-agent parser still reports the browser as
	// "Bot" and the OS as "Other", so the click earns neither the browser nor the OS
	// credit. The two signals stay independent: an
	// asserted floor of 0.5 here would have been asserting the wrong thing.
	if unfiltered.ClickScore == 0.1 {
		t.Error("unfiltered bot took the bot short-circuit; it is being counted as human elsewhere")
	}
	if unfiltered.ClickScore <= filtered.ClickScore {
		t.Errorf("unfiltered ClickScore %v should exceed filtered %v",
			unfiltered.ClickScore, filtered.ClickScore)
	}
	// Both are still detected. Nothing above depends on losing that.
	if !filtered.BotDetected || !unfiltered.BotDetected {
		t.Error("both clicks should be detected as bots regardless of scoring")
	}
}
