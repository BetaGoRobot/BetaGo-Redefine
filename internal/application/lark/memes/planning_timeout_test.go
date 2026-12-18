package memes

import (
	"context"
	"testing"
	"time"
)

func TestReferenceServicePropagatesTwoMinutePlanningBudget(t *testing.T) {
	model, retriever := referenceDeps()
	service, err := NewReferenceService(ReferenceDependencies{model, retriever}, ReferenceOptions{RequestTimeout: 180 * time.Second, StageTimeout: 120 * time.Second})
	if err != nil {
		t.Fatalf("requested planning/retrieval budgets rejected: %v", err)
	}
	grounded := &GroundedReferenceService{base: service}
	ctx, cancel := grounded.stageContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < 119*time.Second || time.Until(deadline) > 120*time.Second {
		t.Fatalf("planning was cut short: deadline=%v", deadline)
	}
	parent, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	bounded, release := grounded.stageContext(parent)
	defer release()
	deadline, _ = bounded.Deadline()
	if remaining := time.Until(deadline); remaining < 600*time.Millisecond || remaining > 800*time.Millisecond {
		t.Fatalf("caller deadline/revalidation reserve lost: %v", remaining)
	}
}
