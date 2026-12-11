package saas

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// Gate copy comes from FeatureMinPlan, so the sentence agrees with the JSON
// requiredPlan the upgrade modal reads.
//
// Early access is why the gate is Pro: Pro unlocks every feature. The message
// has to state that offer, not contradict it.
func TestUpgradeMessageNamesThePlanThatOpensTheGate(t *testing.T) {
	for _, feature := range []string{
		FeatureGeoRouting, FeatureABTesting, FeatureTeamMembers,
		FeatureWhiteLabel, FeatureCSVImport, FeatureWorkflows,
		FeaturePasswordProtection, FeatureLinkExpiration, FeatureDeviceTargeting,
	} {
		msg := UpgradeMessage(feature, "This feature")
		want := PlanDisplayName(minPlanFor(feature))

		// The first tier named must be the one that unlocks it.
		first := "is available on the " + want + " plan."
		if !strings.Contains(msg, first) {
			t.Errorf("%s: message does not name %s as the unlocking plan: %q", feature, want, msg)
		}

		// It must never name a tier above the gate as a requirement, which is the
		// exact failure that talked customers out of a sale.
		for _, higher := range []string{"Business", "Premium"} {
			if higher == want {
				continue
			}
			if strings.Contains(msg, "available on the "+higher+" plan") {
				t.Errorf("%s: message demands %s but the gate opens at %s: %q",
					feature, higher, want, msg)
			}
		}
	}
}

// When a feature's eventual home is above the plan that unlocks it today, say so.
// Dropping the detail would make the pricing page look inconsistent with the app.
func TestUpgradeMessageExplainsTheEarlyAccessOffer(t *testing.T) {
	msg := UpgradeMessage(FeatureGeoRouting, "Geo targeting")
	if !strings.Contains(msg, "Pro plan") {
		t.Fatalf("expected Pro to be named as the unlocking plan: %q", msg)
	}
	if !strings.Contains(msg, "Business") {
		t.Errorf("expected the eventual tier to be mentioned: %q", msg)
	}
	if !strings.Contains(msg, "early access") {
		t.Errorf("expected the offer to be framed as early access: %q", msg)
	}

	// A feature that is natively Pro gets no offer clause, so the copy stays short.
	plain := UpgradeMessage(FeaturePasswordProtection, "Password protection")
	if strings.Contains(plain, "early access") {
		t.Errorf("a natively-Pro feature should not mention the offer: %q", plain)
	}
	if plain != "Password protection is available on the Pro plan." {
		t.Errorf("unexpected copy: %q", plain)
	}
}

// The message and the machine-readable requiredPlan travel in the same response and
// must agree, since the frontend renders one and acts on the other.
func TestWriteUpgradeRequiredAgreesWithItsOwnMessage(t *testing.T) {
	for _, feature := range []string{FeatureGeoRouting, FeatureABTesting, FeatureWhiteLabel} {
		rec := httptest.NewRecorder()
		WriteUpgradeRequired(rec, feature, UpgradeMessage(feature, "This feature"))

		if rec.Code != 403 {
			t.Errorf("%s: status = %d, want 403", feature, rec.Code)
		}
		var body struct {
			Error        string `json:"error"`
			Code         string `json:"code"`
			Feature      string `json:"feature"`
			RequiredPlan string `json:"requiredPlan"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: decode: %v", feature, err)
		}
		if body.Code != "upgrade_required" {
			t.Errorf("%s: code = %q", feature, body.Code)
		}
		if body.Feature != feature {
			t.Errorf("%s: feature = %q", feature, body.Feature)
		}
		wantPlan := PlanDisplayName(body.RequiredPlan)
		if !strings.Contains(body.Error, "available on the "+wantPlan+" plan.") {
			t.Errorf("%s: requiredPlan is %q (%s) but the message reads %q",
				feature, body.RequiredPlan, wantPlan, body.Error)
		}
	}
}

// Every plan id the grant paths accept must have a display name, or a gate would
// tell a customer to upgrade to the "Pro" fallback regardless of the real tier.
func TestPlanDisplayNameCoversEveryGrantablePlan(t *testing.T) {
	// Mirrors the switch in devGrantPlanHandler and adminWorkspacePlanHandler.
	for id, want := range map[string]string{
		"free": "Free", "basic": "Free", "pro": "Pro",
		"intermediate": "Business", "advanced": "Premium",
	} {
		if got := PlanDisplayName(id); got != want {
			t.Errorf("PlanDisplayName(%q) = %q, want %q", id, got, want)
		}
	}
	if got := PlanDisplayName("  PRO  "); got != "Pro" {
		t.Errorf("expected trimming and case folding, got %q", got)
	}
}

// Anything in featureEventualPlan must sit at or above its gate. An entry below the
// gate would produce nonsense: "normally part of Free, included with Pro".
func TestFeatureEventualPlanIsNeverBelowTheGate(t *testing.T) {
	rank := map[string]int{"free": 0, "basic": 0, "pro": 1, "intermediate": 2, "advanced": 3}
	for feature, eventual := range featureEventualPlan {
		required := minPlanFor(feature)
		if rank[eventual] < rank[required] {
			t.Errorf("%s: eventual plan %q ranks below its gate %q", feature, eventual, required)
		}
	}
}
