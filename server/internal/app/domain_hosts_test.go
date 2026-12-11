package app

import (
	"context"
	"strings"
	"testing"
)

// White-label host lookup normalisation

func TestStripHostPortNormalisesHost(t *testing.T) {
	// A Host header with an explicit port must still match its domain.
	if got := stripHostPort("Dashboards.Acme.com:8443"); got != "dashboards.acme.com" {
		t.Fatalf("stripHostPort = %q, want %q", got, "dashboards.acme.com")
	}
}

// "This domain is already in use." on its own sends people hunting for a problem
// on the screen they are looking at, when the commonest cause is that the domain
// sits in another workspace they own, which that screen cannot show them.
//
// The upgrade names the workspace, but only when the caller has access to it.
// Confirming that a stranger holds a specific domain would turn this endpoint into
// a tenant-enumeration tool, so without a resolvable workspace the message must
// fall back to the generic one.

const genericDomainInUse = "This domain is already in use."

// With no database there is nothing to resolve, so the generic message stands.
// This is also the startup and test path, and it must not panic.
func TestDomainInUseMessage_FallsBackWithoutADatabase(t *testing.T) {
	got := domainInUseMessage(context.Background(), "example.com", "11111111-1111-1111-1111-111111111111")
	if got != genericDomainInUse {
		t.Fatalf("got %q, want the generic message", got)
	}
}

// An anonymous caller must never be told who holds a domain.
func TestDomainInUseMessage_AnonymousCallerGetsNothingSpecific(t *testing.T) {
	got := domainInUseMessage(context.Background(), "example.com", "")
	if got != genericDomainInUse {
		t.Fatalf("got %q, want the generic message for an anonymous caller", got)
	}
}

// The message must never carry a workspace name it did not resolve, and must not
// echo anything beyond the domain the caller themselves supplied.
func TestDomainInUseMessage_LeaksNothingOnTheFallbackPath(t *testing.T) {
	got := domainInUseMessage(context.Background(), "someone-elses-domain.com", "22222222-2222-2222-2222-222222222222")
	if strings.Contains(got, "workspace") {
		t.Fatalf("fallback message mentions a workspace: %q", got)
	}
	if strings.Contains(got, "someone-elses-domain.com") {
		t.Fatalf("fallback message echoes the domain, which the caller could use to "+
			"probe for existence: %q", got)
	}
}
