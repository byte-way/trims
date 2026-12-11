package app

import (
	"net/http/httptest"
	"testing"
)

func TestAnalyticsCacheKeyCoversFilters(t *testing.T) {
	a := httptest.NewRequest("GET", "/api/analytics/summary?days=30&countries=US", nil)
	b := httptest.NewRequest("GET", "/api/analytics/summary?days=30&countries=DE", nil)
	c := httptest.NewRequest("GET", "/api/analytics/summary?countries=US&days=30&_=123", nil)
	codes := []string{"b", "a"}
	ka := analyticsCacheKey("p", "u", codes, a, 30)
	if ka == analyticsCacheKey("p", "u", codes, b, 30) {
		t.Error("different filters must give different cache keys")
	}
	if ka != analyticsCacheKey("p", "u", []string{"a", "b"}, c, 30) {
		t.Error("param order, code order and cache busters must not change the key")
	}
	if !analyticsHasFilters(a) || analyticsHasFilters(httptest.NewRequest("GET", "/x?days=7", nil)) {
		t.Error("analyticsHasFilters misclassified")
	}
}
