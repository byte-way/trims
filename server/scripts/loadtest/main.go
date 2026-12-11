// Command loadtest measures the three capacity numbers that matter for a launch:
// redirect throughput, dashboard concurrency, and signup throughput.
//
// It models the real request mix rather than hammering one endpoint, because the
// dashboard fires many queries per page. From analytics/page.tsx a single load is
// 5-7 requests on the Traffic tab and up to 13 on Insights, and open tabs keep
// polling (notifications 60s, alerts 60s, live click feed 15s). That polling is
// why "concurrent users" is several times higher than "requests/sec".
//
// Usage (run from a machine with network access to the target):
//
//	go run ./scripts/loadtest -url https://api.example.com -mode redirect -code abc123 -conc 200 -dur 30s
//	go run ./scripts/loadtest -url https://api.example.com -mode dashboard -token trims_xxx -workspace <uuid> -conc 50 -dur 30s
//	go run ./scripts/loadtest -url https://api.example.com -mode signup -conc 20 -dur 30s
//
// -mode signup creates real users. Never point it at production.
package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	target    = flag.String("url", "http://localhost:8080", "base URL of the backend")
	mode      = flag.String("mode", "redirect", "redirect | dashboard | signup | health")
	code      = flag.String("code", "", "short code to hit in redirect mode")
	token     = flag.String("token", "", "API token (trims_...) for dashboard mode")
	workspace = flag.String("workspace", "", "workspace id for dashboard mode")
	conc      = flag.Int("conc", 50, "concurrent workers")
	dur       = flag.Duration("dur", 20*time.Second, "test duration")
	confirm   = flag.Bool("yes-create-users", false, "required for signup mode")
)

type result struct {
	latency time.Duration
	status  int
	err     bool
}

func main() {
	flag.Parse()
	base := strings.TrimRight(*target, "/")

	if *mode == "signup" && !*confirm {
		fmt.Println("signup mode creates real users. Re-run with -yes-create-users if that is intended.")
		fmt.Println("NEVER run this against production.")
		os.Exit(1)
	}
	if *mode == "redirect" && *code == "" {
		fmt.Println("-code is required in redirect mode (create a link first)")
		os.Exit(1)
	}
	if *mode == "dashboard" && (*token == "" || *workspace == "") {
		fmt.Println("-token and -workspace are required in dashboard mode")
		os.Exit(1)
	}

	// Redirects must not be followed: we are measuring the 301 itself, and
	// following it would measure the destination site instead.
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			MaxIdleConns:        *conc * 2,
			MaxIdleConnsPerHost: *conc * 2,
			MaxConnsPerHost:     *conc * 2,
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()

	var (
		mu      sync.Mutex
		results []result
		reqs    atomic.Int64
	)

	fmt.Printf("loadtest mode=%s target=%s conc=%d dur=%s\n\n", *mode, base, *conc, *dur)

	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < *conc; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			local := make([]result, 0, 256)
			for ctx.Err() == nil {
				var rs []result
				switch *mode {
				case "redirect":
					rs = []result{do(ctx, client, "GET", base+"/"+*code, nil)}
				case "health":
					rs = []result{do(ctx, client, "GET", base+"/api/health", nil)}
				case "dashboard":
					rs = dashboardPageLoad(ctx, client, base)
				case "signup":
					rs = []result{signup(ctx, client, base, worker)}
				}
				local = append(local, rs...)
				reqs.Add(int64(len(rs)))
			}
			mu.Lock()
			results = append(results, local...)
			mu.Unlock()
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	report(results, elapsed, *mode, *conc)
}

// dashboardPageLoad reproduces one Traffic-tab page load: the queries that
// analytics/page.tsx fires unconditionally. Counting these together is what makes
// the result translatable into concurrent users.
func dashboardPageLoad(ctx context.Context, c *http.Client, base string) []result {
	ws := "?workspace=" + *workspace
	endpoints := []string{
		"/api/analytics/summary" + ws + "&period=30d",
		"/api/analytics/top-links" + ws + "&period=30d&limit=10",
		"/api/domains" + ws,
		"/api/campaigns",
		"/api/tags" + ws,
		"/api/billing" + ws,
		"/api/notifications",
	}
	out := make([]result, 0, len(endpoints))
	for _, e := range endpoints {
		out = append(out, do(ctx, c, "GET", base+e, nil))
	}
	return out
}

func signup(ctx context.Context, c *http.Client, base string, worker int) result {
	n := time.Now().UnixNano()
	body := fmt.Sprintf(`{"name":"Load Test","email":"load+%d-%d@loadtest.invalid",`+
		`"password":"Load-Test-Pass!234","workspace_name":"LT","workspace_slug":"lt-%d-%d","plan":"free"}`,
		worker, n, worker, n)
	return do(ctx, c, "POST", base+"/api/auth/register", strings.NewReader(body))
}

func do(ctx context.Context, c *http.Client, method, url string, body *strings.Reader) result {
	var req *http.Request
	var err error
	if body != nil {
		req, err = http.NewRequestWithContext(ctx, method, url, body)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, url, nil)
	}
	if err != nil {
		return result{err: true}
	}
	req.Header.Set("Content-Type", "application/json")
	if *token != "" {
		req.Header.Set("Authorization", "Bearer "+*token)
	}
	// Vary the UA slightly: bot detection throttles uniform traffic, which would
	// otherwise show up as a false capacity limit.
	req.Header.Set("User-Agent", fmt.Sprintf("trims-loadtest/1.0 (run %d)", rand.Intn(1000)))

	t0 := time.Now()
	resp, err := c.Do(req)
	lat := time.Since(t0)
	if err != nil {
		return result{latency: lat, err: true}
	}
	defer resp.Body.Close()
	// Drain so the connection can be reused; otherwise every request opens a new
	// socket and you measure connection setup instead of the server.
	buf := make([]byte, 4096)
	for {
		if _, e := resp.Body.Read(buf); e != nil {
			break
		}
	}
	return result{latency: lat, status: resp.StatusCode}
}

func report(rs []result, elapsed time.Duration, mode string, conc int) {
	if len(rs) == 0 {
		fmt.Println("no results")
		return
	}
	lat := make([]time.Duration, 0, len(rs))
	statuses := map[int]int{}
	errs := 0
	for _, r := range rs {
		if r.err {
			errs++
			continue
		}
		lat = append(lat, r.latency)
		statuses[r.status]++
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })

	rps := float64(len(rs)) / elapsed.Seconds()
	fmt.Printf("requests    : %d in %s\n", len(rs), elapsed.Round(time.Millisecond))
	fmt.Printf("throughput  : %.1f req/sec\n", rps)
	fmt.Printf("errors      : %d (%.2f%%)\n", errs, 100*float64(errs)/float64(len(rs)))
	fmt.Printf("statuses    : ")
	codes := make([]int, 0, len(statuses))
	for c := range statuses {
		codes = append(codes, c)
	}
	sort.Ints(codes)
	for _, c := range codes {
		fmt.Printf("%d=%d ", c, statuses[c])
	}
	fmt.Println()
	if len(lat) > 0 {
		fmt.Printf("latency     : p50=%s p90=%s p99=%s max=%s\n",
			pct(lat, 50).Round(time.Millisecond),
			pct(lat, 90).Round(time.Millisecond),
			pct(lat, 99).Round(time.Millisecond),
			lat[len(lat)-1].Round(time.Millisecond))
	}

	// Translate throughput into the number the launch plan needs.
	fmt.Printf("\n--- interpretation ---\n")
	switch mode {
	case "redirect":
		fmt.Printf("Sustained redirects: %.0f/sec = %.1fM/day at this rate.\n", rps, rps*86400/1e6)
	case "dashboard":
		perLoad := 7.0
		loads := rps / perLoad
		fmt.Printf("Full page loads    : %.1f/sec (%.0f requests each)\n", loads, perLoad)
		// An engaged user triggers a load or tab switch roughly every 30s; an idle
		// open tab only polls (notifications 60s, live feed 15s).
		fmt.Printf("Concurrent users   : ~%.0f actively clicking (1 action/30s)\n", loads*30)
		fmt.Printf("                     ~%.0f idle tabs open (polling only)\n", rps*60)
	case "signup":
		fmt.Printf("Signups            : %.1f/sec sustained\n", rps)
		fmt.Printf("1 lakh signups      : %.1f hours at this rate\n", 100000/rps/3600)
		fmt.Printf("NOTE: this is argon2id-bound. See scripts/bench-auth for the ceiling.\n")
	}
	if errs > 0 || statuses[429] > 0 || statuses[500] > 0 {
		fmt.Printf("\nWARNING: errors/429s/500s present - you have found a real limit,\n")
		fmt.Printf("not just a throughput number. Check server logs before trusting the rate.\n")
	}
	_ = conc
}

func pct(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := (p * len(sorted)) / 100
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}
