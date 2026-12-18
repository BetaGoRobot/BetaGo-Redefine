package memeruntime

import "testing"

func TestSettingsAllowTwoMinutePlanningWithinThreeMinuteRetrieval(t *testing.T) {
	cfg := Settings{Enabled: true, DatabaseURL: "postgres://fixture", QueryModel: "query", EmbeddingModel: "embedding", RequestTimeoutSeconds: 180, QueryTimeoutSeconds: 120}
	got, err := cfg.Normalize()
	if err != nil {
		t.Fatalf("requested planning/retrieval budgets rejected: %v", err)
	}
	if got.RequestTimeoutSeconds != 180 || got.QueryTimeoutSeconds != 120 {
		t.Fatalf("budgets changed: request=%d query=%d", got.RequestTimeoutSeconds, got.QueryTimeoutSeconds)
	}
	for _, budgets := range [][2]int{{181, 120}, {180, 181}, {119, 120}} {
		bad := cfg
		bad.RequestTimeoutSeconds, bad.QueryTimeoutSeconds = budgets[0], budgets[1]
		if _, err := bad.Normalize(); err == nil {
			t.Fatalf("invalid budgets accepted: %v", budgets)
		}
	}
}
