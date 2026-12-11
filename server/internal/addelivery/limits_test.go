package addelivery

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// A byte cut through a multi-byte character makes Postgres reject the stored
// error, so the delivery would never be marked and would be re-sent forever.
func TestTrimAndSnippetStayValidUTF8(t *testing.T) {
	s := strings.Repeat("a", 499) + "é" + "tail"
	if got := trim(s); !utf8.ValidString(got) || len(got) > 500 {
		t.Fatalf("trim: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
	if got := snippet([]byte(s)); !utf8.ValidString(got) || len(got) > 500 {
		t.Fatalf("snippet: valid=%v len=%d", utf8.ValidString(got), len(got))
	}
	if trim("short") != "short" {
		t.Fatal("short strings pass unchanged")
	}
}

// Edits get the create limits (checked before any database work).
func TestUpdateDestinationRejectsOversizedFields(t *testing.T) {
	long := strings.Repeat("x", 300)
	token := strings.Repeat("t", maxAccessTokenLen+1)
	for _, in := range []UpdateDestinationInput{
		{AccountID: &long},
		{AdAccountID: &long},
		{Name: &long},
		{AccessToken: &token},
	} {
		if err := UpdateDestination(context.Background(), "ws", "id", in); err == nil || !isTooLong(err) {
			t.Errorf("input %+v: err = %v, want field too long", in, err)
		}
	}
}

func isTooLong(err error) bool { return err != nil && err.Error() == "field too long" }
