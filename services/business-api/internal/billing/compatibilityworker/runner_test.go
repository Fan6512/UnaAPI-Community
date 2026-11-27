package compatibilityworker

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

type verifierFunc func(context.Context, billing.CompatibilityCheck) (string, error)

func (f verifierFunc) Verify(ctx context.Context, check billing.CompatibilityCheck) (string, error) {
	return f(ctx, check)
}

func TestReviewEnabledFailsClosedAndRefreshesEvidence(t *testing.T) {
	store := billing.NewMemory()
	check := validCheck(t, store)
	if _, err := store.TransitionCompatibility(context.Background(), check.ID, billing.CompatibilityCandidate, billing.CompatibilityCanary, "开始"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TransitionCompatibility(context.Background(), check.ID, billing.CompatibilityCanary, billing.CompatibilityEnabled, "通过"); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Repository: store, Verifier: verifierFunc(func(_ context.Context, current billing.CompatibilityCheck) (string, error) {
		if current.ID == check.ID {
			return "evidence/reviewed.json", nil
		}
		return "", errors.New("unexpected check")
	})}
	results, err := runner.ReviewEnabled(context.Background(), 1, rand.New(rand.NewSource(1)))
	if err != nil || len(results) != 1 || results[0].State != billing.CompatibilityEnabled || results[0].EvidenceRef != "evidence/reviewed.json" {
		t.Fatalf("review result=%+v err=%v", results, err)
	}
	runner.Verifier = verifierFunc(func(context.Context, billing.CompatibilityCheck) (string, error) { return "", errors.New("drift") })
	results, err = runner.ReviewEnabled(context.Background(), 1, rand.New(rand.NewSource(1)))
	if err != nil || len(results) != 1 || results[0].State != billing.CompatibilityFailed {
		t.Fatalf("failed review result=%+v err=%v", results, err)
	}
}

func TestRunnerPromotesOnlyAfterVerifierEvidence(t *testing.T) {
	store := billing.NewMemory()
	check := validCheck(t, store)
	runner := Runner{Repository: store, Verifier: verifierFunc(func(_ context.Context, _ billing.CompatibilityCheck) (string, error) {
		return "evidence/canary-1.json", nil
	})}
	result, processed, err := runner.RunOnce(context.Background(), check)
	if err != nil || !processed || result.State != billing.CompatibilityEnabled || result.EvidenceRef != "evidence/canary-1.json" {
		t.Fatalf("run result=%+v processed=%v err=%v", result, processed, err)
	}
}

func TestRunnerFailsClosedOnVerifierError(t *testing.T) {
	store := billing.NewMemory()
	check := validCheck(t, store)
	wantErr := errors.New("upstream unavailable")
	runner := Runner{Repository: store, Verifier: verifierFunc(func(_ context.Context, _ billing.CompatibilityCheck) (string, error) { return "", wantErr })}
	result, processed, err := runner.RunOnce(context.Background(), check)
	if !processed || !errors.Is(err, wantErr) || result.State != billing.CompatibilityFailed {
		t.Fatalf("run result=%+v processed=%v err=%v", result, processed, err)
	}
}

func TestRunCandidateBatchContinuesAfterModelFailure(t *testing.T) {
	store := billing.NewMemory()
	failing := validCheck(t, store)
	passing := validCheckWithModel(t, store, "una-text-2")
	runner := Runner{Repository: store, Verifier: verifierFunc(func(_ context.Context, check billing.CompatibilityCheck) (string, error) {
		if check.ID == failing.ID {
			return "", errors.New("upstream rejected canary")
		}
		if check.ID == passing.ID {
			return "evidence/passing.json", nil
		}
		return "", errors.New("unexpected check")
	})}
	report, err := runner.RunCandidateBatch(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if report.CandidatesSeen != 2 || report.CandidatesEnabled != 1 || report.CandidatesFailed != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	failed, err := store.GetCompatibility(context.Background(), failing.ID)
	if err != nil || failed.State != billing.CompatibilityFailed {
		t.Fatalf("failed canary=%+v err=%v", failed, err)
	}
	enabled, err := store.GetCompatibility(context.Background(), passing.ID)
	if err != nil || enabled.State != billing.CompatibilityEnabled {
		t.Fatalf("enabled canary=%+v err=%v", enabled, err)
	}
}

func TestRunReviewBatchCountsFailedReviews(t *testing.T) {
	store := billing.NewMemory()
	check := validCheck(t, store)
	if _, err := store.TransitionCompatibility(context.Background(), check.ID, billing.CompatibilityCandidate, billing.CompatibilityCanary, "canary"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TransitionCompatibility(context.Background(), check.ID, billing.CompatibilityCanary, billing.CompatibilityEnabled, "enabled"); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Repository: store, Verifier: verifierFunc(func(context.Context, billing.CompatibilityCheck) (string, error) {
		return "", errors.New("drift")
	})}
	report, err := runner.RunReviewBatch(context.Background(), 1, rand.New(rand.NewSource(1)))
	if err != nil {
		t.Fatal(err)
	}
	if report.EnabledReviewed != 1 || report.EnabledFailed != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestRunnerDoesNotAutomaticallyCanaryComplexCapabilities(t *testing.T) {
	store := billing.NewMemory()
	check := validCheck(t, store)
	check.Key.CapabilityClass = billing.CapabilityVision
	if err := check.Validate(); err != nil {
		t.Fatal(err)
	}
	store = billing.NewMemory()
	service, err := billing.NewCompatibilityService(store)
	if err != nil {
		t.Fatal(err)
	}
	check, err = service.Create(context.Background(), billing.CompatibilityActor{UserID: "admin", Role: "admin", Assurance: "step_up"}, check)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	runner := Runner{Repository: store, Verifier: verifierFunc(func(context.Context, billing.CompatibilityCheck) (string, error) {
		calls++
		return "evidence/should-not-exist.json", nil
	})}
	result, processed, err := runner.RunOnce(context.Background(), check)
	if err != nil || processed || result.State != billing.CompatibilityCandidate || calls != 0 {
		t.Fatalf("complex check must remain candidate: result=%+v processed=%v calls=%d err=%v", result, processed, calls, err)
	}
}

func TestRunCandidateBatchPromotesFiftyTextModels(t *testing.T) {
	store := billing.NewMemory()
	for i := 0; i < 50; i++ {
		validCheckWithModel(t, store, fmt.Sprintf("una-text-%02d", i))
	}
	runner := Runner{Repository: store, Verifier: verifierFunc(func(_ context.Context, check billing.CompatibilityCheck) (string, error) {
		return "evidence/" + check.ID + ".json", nil
	})}
	report, err := runner.RunCandidateBatch(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	if report.CandidatesSeen != 50 || report.CandidatesEnabled != 50 || report.CandidatesFailed != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
}

func TestRunnerStopsPromptlyOnCancellation(t *testing.T) {
	store := billing.NewMemory()
	runner := Runner{Repository: store, Verifier: verifierFunc(func(context.Context, billing.CompatibilityCheck) (string, error) {
		return "evidence/unreachable.json", nil
	})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runner.Run(ctx, ScheduleConfig{
			CandidateBatchSize: 1, CandidateInterval: time.Hour,
			ReviewSampleSize: 1, ReviewInterval: time.Hour,
		}, rand.New(rand.NewSource(1)), nil)
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("run error = %v, want context canceled", err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("runner did not stop promptly after cancellation")
	}
}

func validCheck(t *testing.T, store *billing.Memory) billing.CompatibilityCheck {
	return validCheckWithModel(t, store, "una-text")
}

func validCheckWithModel(t *testing.T, store *billing.Memory, model string) billing.CompatibilityCheck {
	t.Helper()
	service, err := billing.NewCompatibilityService(store)
	if err != nil {
		t.Fatal(err)
	}
	value, err := service.Create(context.Background(), billing.CompatibilityActor{UserID: "admin", Role: "admin", Assurance: "step_up"}, billing.CompatibilityCheck{Model: model, Key: billing.CompatibilityKey{ChannelID: "channel-1", AdapterProtocol: "openai", CapabilityClass: billing.CapabilityTextOnly, RequestType: billing.RequestChat, BillingUnit: billing.PerToken, LogSchemaVersion: "billing.v1"}, EvidenceRef: "evidence/input.json"})
	if err != nil {
		t.Fatal(err)
	}
	return value
}
