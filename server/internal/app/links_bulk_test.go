package app

import (
	"testing"
)

// Bulk caps

func TestBulkCapsAreDefined(t *testing.T) {
	// TagIDs is capped as LinkIDs is, so one request cannot amplify into an
	// unbounded NxM write.
	if MaxBulkTags <= 0 {
		t.Fatalf("MaxBulkTags must be positive, got %d", MaxBulkTags)
	}
	if MaxBulkLinks <= 0 {
		t.Fatalf("MaxBulkLinks must be positive, got %d", MaxBulkLinks)
	}
	if maxRotationURLs <= 0 || maxABVariants <= 0 {
		t.Fatalf("rotation/variant caps must be positive")
	}
	if maxWorkspaceShortCodes <= 0 {
		t.Fatalf("short-code load cap must be positive")
	}
	if defaultLinksPageSize <= 0 {
		t.Fatalf("links list must have a default page size")
	}
}
