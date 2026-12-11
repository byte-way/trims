package shopifyintegration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeShopify answers the Admin GraphQL shop query for one store and token.
func fakeShopify(t *testing.T, domain, token string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Shopify-Access-Token") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"shop":{"myshopifyDomain":"` + domain + `"}}}`))
	}))
	t.Cleanup(srv.Close)
	origURL, origClient := shopifyGraphQLURL, shopifyVerifyClient
	shopifyGraphQLURL = func(string) string { return srv.URL }
	// The production client refuses loopback (SSRF guard); the test server is on it.
	shopifyVerifyClient = srv.Client()
	t.Cleanup(func() { shopifyGraphQLURL, shopifyVerifyClient = origURL, origClient })
}

func TestVerifyShopToken(t *testing.T) {
	fakeShopify(t, "real-store.myshopify.com", "shpat_good")
	ctx := context.Background()

	if err := verifyShopToken(ctx, "real-store.myshopify.com", "shpat_good"); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	// Squatting: claiming someone else's store with a token for your own.
	if err := verifyShopToken(ctx, "victim-store.myshopify.com", "shpat_good"); err == nil {
		t.Fatal("a token for another store must not prove ownership")
	}
	if err := verifyShopToken(ctx, "real-store.myshopify.com", "x"); err == nil {
		t.Fatal("an invalid token must be rejected")
	}
}

func TestShopDomainShape(t *testing.T) {
	for d, want := range map[string]bool{
		"real-store.myshopify.com":          true,
		"store1.myshopify.com":              true,
		"evil.example":                      false,
		"real-store.myshopify.com.evil.com": false,
		"x.myshopify.com/../admin":          false,
		"-bad.myshopify.com":                false,
	} {
		if got := shopDomainRe.MatchString(d); got != want {
			t.Errorf("shopDomainRe(%q) = %v, want %v", d, got, want)
		}
	}
}
