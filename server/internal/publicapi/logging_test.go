package publicapi

import "testing"

// Bodies must be off unless explicitly enabled. They were the bulk of api_logs
// storage and can contain customer data.
func TestLogBodies_DefaultsOff(t *testing.T) {
	t.Setenv("API_LOG_BODIES", "")
	if logBodies() {
		t.Fatal("bodies should not be logged by default")
	}
	t.Setenv("API_LOG_BODIES", "true")
	if !logBodies() {
		t.Fatal("API_LOG_BODIES=true should enable body logging")
	}
	t.Setenv("API_LOG_BODIES", "TRUE")
	if !logBodies() {
		t.Fatal("the flag should be case-insensitive")
	}
	t.Setenv("API_LOG_BODIES", "yes")
	if logBodies() {
		t.Fatal("only 'true' should enable body logging")
	}
}

func TestSuccessSampleRate(t *testing.T) {
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "")
	if got := successSampleRate(); got != 0.1 {
		t.Fatalf("got %v, want default 0.1", got)
	}
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "1")
	if got := successSampleRate(); got != 1 {
		t.Fatalf("got %v, want 1", got)
	}
	// Out-of-range and unparseable values must clamp rather than disable logging
	// or divide by zero downstream.
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "5")
	if got := successSampleRate(); got != 1 {
		t.Fatalf("got %v, want clamped 1", got)
	}
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "-2")
	if got := successSampleRate(); got != 0.1 {
		t.Fatalf("got %v, want default for negative input", got)
	}
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "abc")
	if got := successSampleRate(); got != 0.1 {
		t.Fatalf("got %v, want default for unparseable input", got)
	}
}

// Sampling is counter-based so the rate is exact rather than probabilistic.
func TestSampleSuccess_HitsExactRate(t *testing.T) {
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "0.1")
	sampleCounter.Store(0)
	kept := 0
	for i := 0; i < 1000; i++ {
		if sampleSuccess() {
			kept++
		}
	}
	if kept != 100 {
		t.Fatalf("kept %d of 1000 at rate 0.1, want exactly 100", kept)
	}
}

func TestSampleSuccess_RateOneKeepsEverything(t *testing.T) {
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "1")
	sampleCounter.Store(0)
	for i := 0; i < 50; i++ {
		if !sampleSuccess() {
			t.Fatal("rate 1 must keep every request")
		}
	}
}

func TestSampleSuccess_RateZeroKeepsNothing(t *testing.T) {
	t.Setenv("API_LOG_SUCCESS_SAMPLE", "0")
	sampleCounter.Store(0)
	for i := 0; i < 50; i++ {
		if sampleSuccess() {
			t.Fatal("rate 0 must keep nothing")
		}
	}
}
