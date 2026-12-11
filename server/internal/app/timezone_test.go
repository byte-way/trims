package app

import "testing"

// The timezone preference is validated in the API rather than by a CHECK
// constraint, because the IANA database gains and renames zones a few times a
// year and a hardcoded list would start rejecting legitimate values. That makes
// these the only guard on what reaches the column.

func TestIsValidTimeZone_AcceptsRealZones(t *testing.T) {
	for _, tz := range []string{
		"UTC",
		"Europe/London",
		"America/New_York",
		"Asia/Kolkata",
		"Australia/Sydney",
		"Pacific/Auckland",
	} {
		if !isValidTimeZone(tz) {
			t.Fatalf("%q rejected; it is a valid IANA zone", tz)
		}
	}
}

// The empty string must be rejected here even though time.LoadLocation("")
// succeeds and returns UTC. Accepting it would store "" as though the user had
// chosen UTC, when what they meant was "clear my preference and follow my
// browser", which the handler represents as a NULL column, not as "".
func TestIsValidTimeZone_RejectsEmptyString(t *testing.T) {
	if isValidTimeZone("") {
		t.Fatal(`"" accepted; LoadLocation("") silently means UTC and would be ` +
			`stored as a real choice`)
	}
}

// "Local" is accepted by time.LoadLocation but means the SERVER's zone. Stored as
// a user preference it would render differently depending on where the process
// happens to run, which is not a preference at all.
func TestIsValidTimeZone_RejectsLocal(t *testing.T) {
	if isValidTimeZone("Local") {
		t.Fatal(`"Local" accepted; it resolves to the server's zone, not the user's`)
	}
}

func TestIsValidTimeZone_RejectsJunk(t *testing.T) {
	for _, tz := range []string{
		"Mars/Olympus_Mons",
		"Europe/Nowhere",
		"GMT+5",              // not an IANA name
		"../../etc/passwd",   // path traversal: LoadLocation reads from the tzdata dir
		"Europe/London\x00x", // NUL injection
		"europe/london",      // zone names are case sensitive
	} {
		if isValidTimeZone(tz) {
			t.Fatalf("%q accepted; it is not a loadable zone", tz)
		}
	}
}

// A length cap keeps an absurd value out of the column and bounds the work
// LoadLocation does on a hostile input.
func TestIsValidTimeZone_RejectsOverlongInput(t *testing.T) {
	long := ""
	for i := 0; i < 200; i++ {
		long += "a"
	}
	if isValidTimeZone(long) {
		t.Fatal("a 200-character value was accepted")
	}
}
