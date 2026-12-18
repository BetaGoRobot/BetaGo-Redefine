package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/BetaGoRobot/BetaGo-Redefine/internal/application/lark/memes"
)

func TestMemeReferenceLookupAllowsThreeMinuteBudgetAndHonorsCaller(t *testing.T) {
	for _, callerBudget := range []time.Duration{0, 10 * time.Second} {
		t.Run(callerBudget.String(), func(t *testing.T) {
			ctx := context.Background()
			if callerBudget > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, callerBudget)
				defer cancel()
			}
			called := false
			installReferenceProvider(t, func(lookup context.Context, _, _ string, _ []memes.Turn) memes.ReferenceResult {
				called = true
				deadline, ok := lookup.Deadline()
				want := 180 * time.Second
				if callerBudget > 0 {
					want = callerBudget - 3*time.Second
				}
				if remaining := time.Until(deadline); !ok || remaining < want-time.Second || remaining > want {
					t.Fatalf("lookup budget: remaining=%v want=%v", remaining, want)
				}
				return memes.ReferenceResult{Status: memes.ReferenceStatusEmpty}
			})
			withMemeReferencePlan(ctx, referenceEvent(), StandardChatPlan{})
			if !called {
				t.Fatal("planning lookup skipped")
			}
		})
	}
}
