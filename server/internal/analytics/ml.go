package analytics

import (
	"math"
	randv2 "math/rand/v2"
	"sort"
	"strings"
	"time"
)

// Linear regression: trend detection

// TrendResult holds the output of a linear regression on a time series.
type TrendResult struct {
	Slope     float64 `json:"slope"`
	Intercept float64 `json:"intercept"`
	R2        float64 `json:"r2"`
	PValue    float64 `json:"p_value"`
	Direction string  `json:"direction"` // "rising"|"falling"|"stable"
	GrowthPct float64 `json:"growth_rate_pct"`
}

// LinearRegression fits y = slope*x + intercept over the index-based series.
// Returns trend direction, R², approximate p-value, and week-over-week growth.
func LinearRegression(y []float64) TrendResult {
	n := float64(len(y))
	if n < 3 {
		return TrendResult{Direction: "stable"}
	}

	var sumX, sumY, sumXY, sumX2 float64
	for i, v := range y {
		x := float64(i)
		sumX += x
		sumY += v
		sumXY += x * v
		sumX2 += x * x
	}
	denom := n*sumX2 - sumX*sumX
	if denom == 0 {
		return TrendResult{Direction: "stable"}
	}

	slope := (n*sumXY - sumX*sumY) / denom
	intercept := (sumY - slope*sumX) / n
	mean := sumY / n

	var ssTot, ssRes float64
	for i, v := range y {
		pred := slope*float64(i) + intercept
		ssTot += (v - mean) * (v - mean)
		ssRes += (v - pred) * (v - pred)
	}

	r2 := 0.0
	if ssTot > 0 {
		r2 = 1 - ssRes/ssTot
	}

	// Approximate p-value via t-statistic
	se := 0.0
	if n > 2 && (sumX2-sumX*sumX/n) > 0 {
		mse := ssRes / (n - 2)
		se = math.Sqrt(mse / (sumX2 - sumX*sumX/n))
	}
	tStat := 0.0
	if se > 0 {
		tStat = math.Abs(slope / se)
	}
	pValue := 2 * (1 - tDistCDF(tStat, int(n)-2)) // two-tailed

	// Direction threshold: slope must be >2% of mean to be significant
	threshold := math.Abs(mean) * 0.02
	direction := "stable"
	if slope > threshold {
		direction = "rising"
	}
	if slope < -threshold {
		direction = "falling"
	}

	// Week-over-week growth
	growthPct := 0.0
	if len(y) >= 14 {
		last7 := meanSlice(y[len(y)-7:])
		prev7 := meanSlice(y[len(y)-14 : len(y)-7])
		if prev7 > 0 {
			growthPct = (last7 - prev7) / prev7 * 100
		}
	}

	return TrendResult{
		Slope:     roundN(slope, 4),
		Intercept: roundN(intercept, 4),
		R2:        roundN(r2, 4),
		PValue:    roundN(pValue, 6),
		Direction: direction,
		GrowthPct: roundN(growthPct, 2),
	}
}

func meanSlice(s []float64) float64 {
	if len(s) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range s {
		sum += v
	}
	return sum / float64(len(s))
}

// Approximate t-distribution CDF using the regularized incomplete beta function.
func tDistCDF(t float64, df int) float64 {
	if df <= 0 {
		return 0.5
	}
	x := float64(df) / (float64(df) + t*t)
	return 1 - 0.5*regIncBeta(x, float64(df)/2, 0.5)
}

// regIncBeta computes the regularized incomplete beta function I_x(a,b).
// Includes guards for numerical stability with extreme parameter values.
func regIncBeta(x, a, b float64) float64 {
	if x <= 0 || a <= 0 || b <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lbeta := lgamma(a+b) - lgamma(a) - lgamma(b)
	logFront := lbeta + a*math.Log(x) + b*math.Log(1-x) - math.Log(a)
	// Guard against extreme exponents that would produce Inf or NaN
	if logFront < -700 {
		return 0
	}
	if logFront > 700 {
		return 1
	}
	front := math.Exp(logFront)
	result := front * betaCF(x, a, b)
	// Clamp result to [0,1] to guard against floating point drift
	if math.IsNaN(result) || result < 0 {
		return 0
	}
	if result > 1 {
		return 1
	}
	return result
}

func betaCF(x, a, b float64) float64 {
	const (
		maxIter = 200
		eps     = 3e-7
	)
	qab := a + b
	qap := a + 1
	qam := a - 1
	c := 1.0
	d := 1 - qab*x/qap
	if math.Abs(d) < 1e-30 {
		d = 1e-30
	}
	d = 1 / d
	h := d

	for m := 1; m <= maxIter; m++ {
		m2 := 2 * float64(m)
		// even step
		aa := float64(m) * (b - float64(m)) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < 1e-30 {
			d = 1e-30
		}
		c = 1 + aa/c
		if math.Abs(c) < 1e-30 {
			c = 1e-30
		}
		d = 1 / d
		h *= d * c

		// odd step
		aa = -(a + float64(m)) * (qab + float64(m)) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < 1e-30 {
			d = 1e-30
		}
		c = 1 + aa/c
		if math.Abs(c) < 1e-30 {
			c = 1e-30
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}

func lgamma(x float64) float64 {
	v, _ := math.Lgamma(x)
	return v
}

// Anomaly detection: EWMA Z-score

// AnomalyResult holds the output of EWMA-based anomaly detection.
type AnomalyResult struct {
	Score      float64 `json:"latest_score"`
	AnomalyIdx []int   `json:"anomaly_indices"`
	Count      int     `json:"count"`
	Rate       float64 `json:"rate"` // anomalies per 30 days
}

// DetectAnomalies uses Exponentially Weighted Moving Average with Z-score
// to identify anomalous points in a time series.
func DetectAnomalies(series []float64, threshold float64) AnomalyResult {
	if len(series) < 5 {
		return AnomalyResult{}
	}

	alpha := 0.3
	ewma := series[0]
	ewmv := 0.0
	var idxs []int
	latestScore := 0.0

	for i, v := range series {
		diff := v - ewma
		ewmv = (1 - alpha) * (ewmv + alpha*diff*diff)
		stddev := math.Sqrt(ewmv)
		zscore := 0.0
		if stddev > 0 {
			zscore = math.Abs(diff) / stddev
		}
		if i == len(series)-1 {
			latestScore = zscore
		}
		if zscore > threshold && i > 0 { // skip first point
			idxs = append(idxs, i)
		}
		ewma = alpha*v + (1-alpha)*ewma
	}

	rate := 0.0
	if len(series) > 0 {
		rate = float64(len(idxs)) / float64(len(series)) * 30
	}
	return AnomalyResult{
		Score:      roundN(latestScore, 4),
		AnomalyIdx: idxs,
		Count:      len(idxs),
		Rate:       roundN(rate, 2),
	}
}

// AnomalyDates converts anomaly indices to ISO date strings given a start date.
func AnomalyDates(indices []int, seriesStart time.Time) []string {
	dates := make([]string, len(indices))
	for i, idx := range indices {
		dates[i] = seriesStart.AddDate(0, 0, idx).Format("2006-01-02")
	}
	return dates
}

// Forecasting: Holt-Winters double exponential smoothing

// ForecastResult holds predicted values with confidence bounds.
type ForecastResult struct {
	Predicted  []float64 `json:"predicted"`
	Upper      []float64 `json:"upper"`
	Lower      []float64 `json:"lower"`
	Confidence float64   `json:"confidence"`
}

// Forecast uses double exponential smoothing (Holt's method) to predict
// future values with 95% confidence intervals.
func Forecast(series []float64, periods int) ForecastResult {
	if len(series) < 5 || periods <= 0 {
		return ForecastResult{Confidence: 0}
	}

	alpha, beta := 0.4, 0.2
	level := series[0]
	trend := series[1] - series[0]

	// Compute residuals for confidence interval estimation
	residuals := make([]float64, 0, len(series)-1)
	for _, v := range series[1:] {
		pred := level + trend
		residuals = append(residuals, v-pred)
		prevLevel := level
		level = alpha*v + (1-alpha)*(level+trend)
		trend = beta*(level-prevLevel) + (1-beta)*trend
	}

	resStd := stddev(residuals)
	z95 := 1.96 // 95% confidence interval

	// Use R² as a proxy for forecast confidence
	trendResult := LinearRegression(series)
	confidence := math.Max(0, math.Min(1, trendResult.R2))

	predicted := make([]float64, periods)
	upper := make([]float64, periods)
	lower := make([]float64, periods)
	for i := 0; i < periods; i++ {
		p := math.Max(0, level+float64(i+1)*trend)
		margin := z95 * resStd * math.Sqrt(float64(i+1))
		predicted[i] = roundN(p, 1)
		upper[i] = roundN(p+margin, 1)
		lower[i] = roundN(math.Max(0, p-margin), 1)
	}

	return ForecastResult{
		Predicted:  predicted,
		Upper:      upper,
		Lower:      lower,
		Confidence: roundN(confidence, 4),
	}
}

func stddev(s []float64) float64 {
	if len(s) == 0 {
		return 0
	}
	m := meanSlice(s)
	variance := 0.0
	for _, v := range s {
		d := v - m
		variance += d * d
	}
	return math.Sqrt(variance / float64(len(s)))
}

// Link decay: exponential fit

// DecayResult describes the exponential decay pattern of a link.
type DecayResult struct {
	HalfLifeDays float64 `json:"half_life_days"`
	DecayRate    float64 `json:"decay_rate"` // λ in C·e^(-λt)
	PeakDay      int     `json:"peak_day"`
}

// ComputeDecay fits an exponential decay curve to the post-peak portion
// of a click time series. Returns half-life and decay rate.
func ComputeDecay(series []float64) DecayResult {
	if len(series) < 7 {
		return DecayResult{}
	}

	// Find peak
	peak := 0.0
	peakDay := 0
	for i, v := range series {
		if v > peak {
			peak = v
			peakDay = i
		}
	}
	if peak == 0 {
		return DecayResult{}
	}

	// Fit decay after peak using log-linear regression
	postPeak := series[peakDay:]
	if len(postPeak) < 3 {
		return DecayResult{}
	}

	logSeries := make([]float64, 0, len(postPeak))
	for _, v := range postPeak {
		if v > 0 {
			logSeries = append(logSeries, math.Log(v))
		} else {
			logSeries = append(logSeries, 0)
		}
	}

	res := LinearRegression(logSeries)
	lambda := -res.Slope
	if lambda <= 0 {
		return DecayResult{HalfLifeDays: 999, PeakDay: peakDay}
	}

	halfLife := math.Log(2) / lambda
	return DecayResult{
		HalfLifeDays: roundN(halfLife, 2),
		DecayRate:    roundN(lambda, 6),
		PeakDay:      peakDay,
	}
}

// K-means visitor segmentation

// Segment represents a visitor cluster with a label and stats.
type Segment struct {
	Label    string     `json:"label"` // "power_user"|"casual"|"bot_risk"
	Count    int        `json:"count"`
	Pct      float64    `json:"pct"`
	Centroid [3]float64 `json:"centroid"` // [clickFreq, hourVariance, recency]
}

// SegmentResult holds the k-means clustering output.
type SegmentResult struct {
	Segments []Segment `json:"segments"`
}

// KMeansSegment clusters visitor feature vectors into 3 segments.
// Features per visitor: [clicksPerSession (normalized), hourEntropy, recencyScore].
func KMeansSegment(points [][3]float64) SegmentResult {
	if len(points) < 3 {
		return SegmentResult{}
	}

	k := 3
	// Initialize centroids using k-means++ strategy
	centroids := kmeansppInit(points, k)
	labels := make([]int, len(points))

	for iter := 0; iter < 50; iter++ {
		// Assignment step
		changed := false
		for i, p := range points {
			best, bestDist := 0, math.MaxFloat64
			for c := 0; c < k; c++ {
				d := euclidean3(p, centroids[c])
				if d < bestDist {
					best = c
					bestDist = d
				}
			}
			if labels[i] != best {
				changed = true
				labels[i] = best
			}
		}
		if !changed {
			break
		}

		// Update step
		var sums [3][3]float64
		counts := [3]int{}
		for i, p := range points {
			c := labels[i]
			for d := 0; d < 3; d++ {
				sums[c][d] += p[d]
			}
			counts[c]++
		}
		for c := 0; c < k; c++ {
			if counts[c] > 0 {
				for d := 0; d < 3; d++ {
					centroids[c][d] = sums[c][d] / float64(counts[c])
				}
			}
		}
	}

	// Build segments
	counts := [3]int{}
	for _, l := range labels {
		counts[l]++
	}

	segs := make([]Segment, k)
	for c := 0; c < k; c++ {
		label := classifySegment(centroids[c][0], centroids[c][1], centroids[c][2])
		segs[c] = Segment{
			Label:    label,
			Count:    counts[c],
			Pct:      roundN(float64(counts[c])/float64(len(points))*100, 2),
			Centroid: centroids[c],
		}
	}

	// Sort by count descending
	sort.Slice(segs, func(i, j int) bool { return segs[i].Count > segs[j].Count })
	return SegmentResult{Segments: segs}
}

// kmeansppInit selects k initial centroids using the k-means++ algorithm
// with true D²-weighted probabilistic sampling.
func kmeansppInit(points [][3]float64, k int) [3][3]float64 {
	var centroids [3][3]float64

	// First centroid: random point
	centroids[0] = points[randv2.IntN(len(points))]

	for c := 1; c < k; c++ {
		// For each point, compute distance to nearest existing centroid
		dists := make([]float64, len(points))
		totalDist := 0.0
		for i, p := range points {
			minD := math.MaxFloat64
			for j := 0; j < c; j++ {
				d := euclidean3(p, centroids[j])
				if d < minD {
					minD = d
				}
			}
			dists[i] = minD * minD // D² weighting
			totalDist += dists[i]
		}

		// True D²-weighted random selection
		if totalDist == 0 {
			centroids[c] = points[c%len(points)]
			continue
		}
		target := randv2.Float64() * totalDist
		cumSum := 0.0
		chosen := 0
		for i, d := range dists {
			cumSum += d
			if cumSum >= target {
				chosen = i
				break
			}
		}
		centroids[c] = points[chosen]
	}

	return centroids
}

func classifySegment(freq, hourVariance, recency float64) string {
	// bot_risk: very high frequency, very low hour variance (machine-like regularity)
	if freq > 0.8 && hourVariance < 0.1 {
		return "bot_risk"
	}
	// power_user: high frequency, varied hours, recent activity
	if freq > 0.5 && recency > 0.5 {
		return "power_user"
	}
	return "casual"
}

func euclidean3(a, b [3]float64) float64 {
	sum := 0.0
	for i := 0; i < 3; i++ {
		d := a[i] - b[i]
		sum += d * d
	}
	return math.Sqrt(sum)
}

// Pattern recognition

// PatternResult holds temporal patterns from click data.
type PatternResult struct {
	PeakHour        int         `json:"peak_hour"`
	BestDayOfWeek   int         `json:"best_day_of_week"` // 0=Sun ... 6=Sat
	WorstDayOfWeek  int         `json:"worst_day_of_week"`
	WeekendBoostPct float64     `json:"weekend_boost_pct"`
	HourlyDist      [24]float64 `json:"hourly_dist"` // normalized
	DailyDist       [7]float64  `json:"daily_dist"`  // normalized
}

// ComputePatterns analyzes temporal distributions of clicks.
func ComputePatterns(hourCounts [24]int, dayCounts [7]int) PatternResult {
	var r PatternResult

	// Peak hour
	peakHour, peakVal := 0, 0
	for h, v := range hourCounts {
		if v > peakVal {
			peakVal = v
			peakHour = h
		}
	}
	r.PeakHour = peakHour

	// Best/worst day of week
	bestDay, bestVal := 0, 0
	worstDay, worstVal := 0, math.MaxInt32
	for d, v := range dayCounts {
		if v > bestVal {
			bestVal = v
			bestDay = d
		}
		if v < worstVal {
			worstVal = v
			worstDay = d
		}
	}
	r.BestDayOfWeek = bestDay
	r.WorstDayOfWeek = worstDay

	// Weekend boost: Sat(6)+Sun(0) avg vs Mon–Fri avg
	weekendSum := float64(dayCounts[0] + dayCounts[6])
	weekdaySum := float64(dayCounts[1] + dayCounts[2] + dayCounts[3] + dayCounts[4] + dayCounts[5])
	weekendAvg := weekendSum / 2
	weekdayAvg := weekdaySum / 5
	if weekdayAvg > 0 {
		r.WeekendBoostPct = roundN((weekendAvg/weekdayAvg-1)*100, 2)
	}

	// Normalized hourly distribution
	totalHour := 0
	for _, v := range hourCounts {
		totalHour += v
	}
	for h, v := range hourCounts {
		if totalHour > 0 {
			r.HourlyDist[h] = roundN(float64(v)/float64(totalHour), 6)
		}
	}

	// Normalized daily distribution
	totalDay := 0
	for _, v := range dayCounts {
		totalDay += v
	}
	for d, v := range dayCounts {
		if totalDay > 0 {
			r.DailyDist[d] = roundN(float64(v)/float64(totalDay), 6)
		}
	}

	return r
}

// Dark social classification (also in ingestion.go)

// DarkSocialBreakdown holds aggregated dark social stats.
type DarkSocialBreakdown struct {
	Total     int            `json:"total"`
	Pct       float64        `json:"pct"`
	Breakdown map[string]int `json:"breakdown"` // source → count
}

// ClassifyDarkSocialSources classifies a batch of UAs into dark social sources.
func ClassifyDarkSocialSources(userAgents []string) DarkSocialBreakdown {
	breakdown := make(map[string]int)
	for _, ua := range userAgents {
		src := ClassifyDarkSocialSource(ua)
		breakdown[src]++
	}
	total := 0
	for _, v := range breakdown {
		total += v
	}
	return DarkSocialBreakdown{
		Total:     total,
		Breakdown: breakdown,
	}
}

// ClassifyDarkSocialSource classifies a single user agent into a dark social source.
func ClassifyDarkSocialSource(ua string) string {
	if ua == "" {
		return "direct/empty"
	}
	lower := strings.ToLower(ua)

	// Messaging apps
	switch {
	case strings.Contains(lower, "whatsapp"):
		return "WhatsApp"
	case strings.Contains(lower, "telegram"):
		return "Telegram"
	case strings.Contains(lower, "signal"):
		return "Signal"
	case strings.Contains(lower, "slack"):
		return "Slack"
	case strings.Contains(lower, "discord"):
		return "Discord"
	case strings.Contains(lower, "messenger") || strings.Contains(lower, "fbav"):
		return "Facebook Messenger"
	case strings.Contains(lower, "snapchat"):
		return "Snapchat"
	case strings.Contains(lower, "line/"):
		return "LINE"
	case strings.Contains(lower, "wechat") || strings.Contains(lower, "micromessenger"):
		return "WeChat"
	case strings.Contains(lower, "kakaotalk"):
		return "KakaoTalk"
	case strings.Contains(lower, "viber"):
		return "Viber"
	case strings.Contains(lower, "skype"):
		return "Skype"
	case strings.Contains(lower, "teams"):
		return "Microsoft Teams"
	case strings.Contains(lower, "zoom"):
		return "Zoom"
	}

	// Social media in-app browsers
	switch {
	case strings.Contains(lower, "instagram"):
		return "Instagram"
	case strings.Contains(lower, "fban") || strings.Contains(lower, "fbios"):
		return "Facebook In-App"
	case strings.Contains(lower, "twitter") || strings.Contains(lower, "twitterbot"):
		return "Twitter/X"
	case strings.Contains(lower, "linkedin"):
		return "LinkedIn"
	case strings.Contains(lower, "tiktok") || strings.Contains(lower, "bytedance"):
		return "TikTok"
	case strings.Contains(lower, "threads"):
		return "Threads"
	case strings.Contains(lower, "bluesky") || strings.Contains(lower, "atproto"):
		return "Bluesky"
	case strings.Contains(lower, "mastodon"):
		return "Mastodon"
	case strings.Contains(lower, "bereal"):
		return "BeReal"
	case strings.Contains(lower, "reddit"):
		return "Reddit"
	case strings.Contains(lower, "pinterest"):
		return "Pinterest"
	}

	// Email clients
	switch {
	case strings.Contains(lower, "thunderbird"):
		return "Email (Thunderbird)"
	case strings.Contains(lower, "outlook"):
		return "Email (Outlook)"
	case strings.Contains(lower, "googleimageproxy") || strings.Contains(lower, "gmail"):
		return "Email (Gmail)"
	case strings.Contains(lower, "yahoo"):
		return "Email (Yahoo)"
	}

	return "unknown"
}

// Geographic diversity

// ClassifyGeoDiversity returns a diversity label based on distinct country count.
func ClassifyGeoDiversity(countryCount int) string {
	switch {
	case countryCount >= 15:
		return "global"
	case countryCount >= 5:
		return "regional"
	default:
		return "local"
	}
}

// Performance benchmark

func roundN(v float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(v*pow) / pow
}
