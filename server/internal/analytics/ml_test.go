package analytics

import (
	"math"
	"testing"
)

func TestLinearRegression_Rising(t *testing.T) {
	// Clearly rising: 10, 20, 30, ...
	y := []float64{10, 20, 30, 40, 50, 60, 70}
	r := LinearRegression(y)
	if r.Direction != "rising" {
		t.Errorf("expected rising, got %s", r.Direction)
	}
	if r.R2 < 0.99 {
		t.Errorf("expected R² ≈ 1.0, got %f", r.R2)
	}
	if r.Slope < 9.0 {
		t.Errorf("expected slope ≈ 10, got %f", r.Slope)
	}
}

func TestLinearRegression_Falling(t *testing.T) {
	y := []float64{70, 60, 50, 40, 30, 20, 10}
	r := LinearRegression(y)
	if r.Direction != "falling" {
		t.Errorf("expected falling, got %s", r.Direction)
	}
	if r.R2 < 0.99 {
		t.Errorf("expected R² ≈ 1.0, got %f", r.R2)
	}
}

func TestLinearRegression_Stable(t *testing.T) {
	y := []float64{50, 50, 50, 50, 50}
	r := LinearRegression(y)
	if r.Direction != "stable" {
		t.Errorf("expected stable, got %s", r.Direction)
	}
}

func TestLinearRegression_TooFewPoints(t *testing.T) {
	y := []float64{10, 20}
	r := LinearRegression(y)
	if r.Direction != "stable" {
		t.Errorf("expected stable for <3 points, got %s", r.Direction)
	}
}

func TestLinearRegression_GrowthPct(t *testing.T) {
	// 14 days: first week avg=10, second week avg=20 -> 100% growth
	y := make([]float64, 14)
	for i := 0; i < 7; i++ {
		y[i] = 10
	}
	for i := 7; i < 14; i++ {
		y[i] = 20
	}
	r := LinearRegression(y)
	if r.GrowthPct < 90 || r.GrowthPct > 110 {
		t.Errorf("expected ~100%% growth, got %f", r.GrowthPct)
	}
}

func TestDetectAnomalies_NoAnomalies(t *testing.T) {
	// Steady series
	series := []float64{10, 10, 10, 10, 10, 10, 10, 10, 10, 10}
	r := DetectAnomalies(series, 2.5)
	if r.Count != 0 {
		t.Errorf("expected 0 anomalies in steady series, got %d", r.Count)
	}
}

func TestDetectAnomalies_WithSpike(t *testing.T) {
	series := []float64{10, 10, 10, 10, 10, 10, 10, 500, 10, 10}
	r := DetectAnomalies(series, 2.0)
	if r.Count == 0 {
		t.Error("expected at least one anomaly from spike")
	}
	// The spike at index 7 should be detected
	found := false
	for _, idx := range r.AnomalyIdx {
		if idx == 7 {
			found = true
		}
	}
	if !found {
		t.Error("expected index 7 to be anomalous")
	}
}

func TestDetectAnomalies_TooFewPoints(t *testing.T) {
	r := DetectAnomalies([]float64{1, 2, 3}, 2.5)
	if r.Count != 0 {
		t.Error("expected no anomalies for < 5 points")
	}
}

func TestForecast_BasicRising(t *testing.T) {
	// Add slight noise so residuals are non-zero (perfect series -> zero stddev)
	series := []float64{10, 22, 28, 41, 49, 62, 68, 81, 89, 102}
	r := Forecast(series, 7)
	if len(r.Predicted) != 7 {
		t.Errorf("expected 7 predictions, got %d", len(r.Predicted))
	}
	// Predictions should be > 100 (continuing the trend)
	if r.Predicted[0] < 90 {
		t.Errorf("first prediction %f should be > 90", r.Predicted[0])
	}
	// Upper should be > predicted
	for i := range r.Predicted {
		if r.Upper[i] < r.Predicted[i] {
			t.Errorf("upper[%d]=%f < predicted[%d]=%f", i, r.Upper[i], i, r.Predicted[i])
		}
		if r.Lower[i] > r.Predicted[i] {
			t.Errorf("lower[%d]=%f > predicted[%d]=%f", i, r.Lower[i], i, r.Predicted[i])
		}
	}
	// Confidence bands should widen over time
	margin0 := r.Upper[0] - r.Lower[0]
	margin6 := r.Upper[6] - r.Lower[6]
	if margin6 <= margin0 {
		t.Error("confidence band should widen over forecast horizon")
	}
}

func TestForecast_TooFewPoints(t *testing.T) {
	r := Forecast([]float64{1, 2, 3}, 7)
	if r.Confidence != 0 {
		t.Error("expected 0 confidence for < 5 points")
	}
}

func TestForecast_NeverNegative(t *testing.T) {
	// Declining series
	series := []float64{100, 80, 60, 40, 20, 10, 5}
	r := Forecast(series, 7)
	for i, v := range r.Lower {
		if v < 0 {
			t.Errorf("lower[%d] = %f is negative", i, v)
		}
	}
	for i, v := range r.Predicted {
		if v < 0 {
			t.Errorf("predicted[%d] = %f is negative", i, v)
		}
	}
}

func TestComputeDecay_ExponentialDecline(t *testing.T) {
	// Simulate: peak at day 2, then exponential decay
	series := []float64{10, 50, 100, 80, 60, 45, 33, 25, 18, 14, 10, 8, 6}
	r := ComputeDecay(series)
	if r.PeakDay != 2 {
		t.Errorf("expected peak at day 2, got %d", r.PeakDay)
	}
	if r.HalfLifeDays <= 0 {
		t.Errorf("expected positive half-life, got %f", r.HalfLifeDays)
	}
	if r.DecayRate <= 0 {
		t.Errorf("expected positive decay rate, got %f", r.DecayRate)
	}
}

func TestComputeDecay_TooFewPoints(t *testing.T) {
	r := ComputeDecay([]float64{10, 20, 30})
	if r.HalfLifeDays != 0 {
		t.Error("expected zero result for < 7 points")
	}
}

func TestComputeDecay_FlatLine(t *testing.T) {
	series := []float64{10, 10, 10, 10, 10, 10, 10, 10, 10, 10}
	r := ComputeDecay(series)
	// Flat line = no decay -> half life should be very large
	if r.HalfLifeDays > 0 && r.HalfLifeDays < 100 {
		t.Errorf("expected large half-life for flat series, got %f", r.HalfLifeDays)
	}
}

func TestKMeansSegment_ThreeGroups(t *testing.T) {
	// Create 3 clear clusters
	var points [][3]float64
	// Power users: high freq, varied hours, recent
	for i := 0; i < 20; i++ {
		points = append(points, [3]float64{0.9, 0.7, 0.9})
	}
	// Casual: low freq, moderate hours, less recent
	for i := 0; i < 30; i++ {
		points = append(points, [3]float64{0.2, 0.4, 0.3})
	}
	// Bots: high freq, very low hour variance
	for i := 0; i < 10; i++ {
		points = append(points, [3]float64{0.95, 0.05, 0.5})
	}

	r := KMeansSegment(points)
	if len(r.Segments) != 3 {
		t.Fatalf("expected 3 segments, got %d", len(r.Segments))
	}

	// Total count should match
	total := 0
	for _, s := range r.Segments {
		total += s.Count
		if s.Pct <= 0 || s.Pct > 100 {
			t.Errorf("invalid pct %f for segment %s", s.Pct, s.Label)
		}
	}
	if total != 60 {
		t.Errorf("expected total 60, got %d", total)
	}
}

func TestKMeansSegment_TooFewPoints(t *testing.T) {
	r := KMeansSegment([][3]float64{{1, 2, 3}})
	if len(r.Segments) != 0 {
		t.Error("expected empty result for < 3 points")
	}
}

func TestComputePatterns_PeakHour(t *testing.T) {
	var hours [24]int
	hours[14] = 100 // 2 PM is peak
	hours[3] = 5
	var days [7]int
	days[1] = 50 // Monday best
	days[0] = 10 // Sunday worst

	r := ComputePatterns(hours, days)
	if r.PeakHour != 14 {
		t.Errorf("expected peak hour 14, got %d", r.PeakHour)
	}
	if r.BestDayOfWeek != 1 {
		t.Errorf("expected best day 1, got %d", r.BestDayOfWeek)
	}
}

func TestComputePatterns_WeekendBoost(t *testing.T) {
	var hours [24]int
	var days [7]int
	// Weekdays: 10 each
	days[1], days[2], days[3], days[4], days[5] = 10, 10, 10, 10, 10
	// Weekend: 20 each -> +100% boost
	days[0], days[6] = 20, 20

	r := ComputePatterns(hours, days)
	if r.WeekendBoostPct < 90 || r.WeekendBoostPct > 110 {
		t.Errorf("expected ~100%% weekend boost, got %f", r.WeekendBoostPct)
	}
}

func TestComputePatterns_NormalizedDist(t *testing.T) {
	var hours [24]int
	hours[0] = 50
	hours[12] = 50
	var days [7]int

	r := ComputePatterns(hours, days)
	if math.Abs(r.HourlyDist[0]-0.5) > 0.01 {
		t.Errorf("expected hourly[0]=0.5, got %f", r.HourlyDist[0])
	}
	if math.Abs(r.HourlyDist[12]-0.5) > 0.01 {
		t.Errorf("expected hourly[12]=0.5, got %f", r.HourlyDist[12])
	}
}

func TestClassifyGeoDiversity(t *testing.T) {
	if ClassifyGeoDiversity(1) != "local" {
		t.Error("expected local for 1 country")
	}
	if ClassifyGeoDiversity(8) != "regional" {
		t.Error("expected regional for 8 countries")
	}
	if ClassifyGeoDiversity(20) != "global" {
		t.Error("expected global for 20 countries")
	}
}

func TestRegIncBeta_ExtremeValues(t *testing.T) {
	// Should not panic or return NaN for extreme parameters
	tests := []struct {
		name    string
		x, a, b float64
	}{
		{"zero_x", 0, 5, 5},
		{"one_x", 1, 5, 5},
		{"tiny_x", 1e-300, 5, 5},
		{"near_one_x", 1 - 1e-15, 5, 5},
		{"large_a", 0.5, 1000, 5},
		{"large_b", 0.5, 5, 1000},
		{"very_small_ab", 0.5, 0.001, 0.001},
		{"zero_a", 0.5, 0, 5},
		{"zero_b", 0.5, 5, 0},
		{"normal", 0.3, 3, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := regIncBeta(tt.x, tt.a, tt.b)
			if math.IsNaN(result) {
				t.Errorf("regIncBeta(%g, %g, %g) = NaN", tt.x, tt.a, tt.b)
			}
			if math.IsInf(result, 0) {
				t.Errorf("regIncBeta(%g, %g, %g) = Inf", tt.x, tt.a, tt.b)
			}
			if result < 0 || result > 1 {
				t.Errorf("regIncBeta(%g, %g, %g) = %g, want [0,1]", tt.x, tt.a, tt.b, result)
			}
		})
	}
}

func TestTDistCDF_EdgeCases(t *testing.T) {
	// df=0 should return 0.5
	if r := tDistCDF(2.0, 0); r != 0.5 {
		t.Errorf("tDistCDF(2, 0) = %f, want 0.5", r)
	}
	// t=0 should be near 0.5
	r := tDistCDF(0, 10)
	if r < 0.45 || r > 0.55 {
		t.Errorf("tDistCDF(0, 10) = %f, want ~0.5", r)
	}
	// Very large t should be near 1
	r = tDistCDF(100, 10)
	if r < 0.99 {
		t.Errorf("tDistCDF(100, 10) = %f, want ~1.0", r)
	}
}

func TestKmeansppInit_IdenticalPoints(t *testing.T) {
	// All identical points: should not panic
	points := make([][3]float64, 10)
	for i := range points {
		points[i] = [3]float64{0.5, 0.5, 0.5}
	}
	centroids := kmeansppInit(points, 3)
	// All centroids should be the same point (since all inputs are identical)
	for c := 0; c < 3; c++ {
		if centroids[c] != [3]float64{0.5, 0.5, 0.5} {
			t.Errorf("centroid %d = %v, want [0.5, 0.5, 0.5]", c, centroids[c])
		}
	}
}

func TestKmeansppInit_TwoDistinctClusters(t *testing.T) {
	// Two clear clusters: centroids should end up near each
	var points [][3]float64
	for i := 0; i < 20; i++ {
		points = append(points, [3]float64{0, 0, 0})
	}
	for i := 0; i < 20; i++ {
		points = append(points, [3]float64{1, 1, 1})
	}
	centroids := kmeansppInit(points, 3)
	// Should not panic and should produce 3 centroids
	for c := 0; c < 3; c++ {
		for d := 0; d < 3; d++ {
			if math.IsNaN(centroids[c][d]) {
				t.Errorf("centroid %d dim %d is NaN", c, d)
			}
		}
	}
}

func TestClassifyDarkSocialSource(t *testing.T) {
	tests := []struct {
		ua     string
		expect string
	}{
		{"", "direct/empty"},
		{"WhatsApp/2.23.20.0", "WhatsApp"},
		{"TelegramBot (like TwitterBot)", "Telegram"},
		{"Mozilla/5.0 (Linux; Android) Slack/4.0", "Slack"},
		{"Mozilla/5.0 (iPhone; CPU) FBAN/MessengerForiOS", "Facebook Messenger"},
		{"Mozilla/5.0 Instagram 290.0", "Instagram"},
		{"Mozilla/5.0 (compatible; TikTok 30.0)", "TikTok"},
		{"Mozilla/5.0 (compatible; Googlebot/2.1)", "unknown"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120", "unknown"},
		{"Mozilla/5.0 Thunderbird/115.0", "Email (Thunderbird)"},
		{"Mozilla/5.0 (compatible; Discordbot/2.0)", "Discord"},
		{"Mozilla/5.0 LinkedIn/1.0", "LinkedIn"},
	}
	for _, tt := range tests {
		t.Run(tt.expect, func(t *testing.T) {
			got := ClassifyDarkSocialSource(tt.ua)
			if got != tt.expect {
				t.Errorf("ClassifyDarkSocialSource(%q) = %q, want %q", tt.ua, got, tt.expect)
			}
		})
	}
}
