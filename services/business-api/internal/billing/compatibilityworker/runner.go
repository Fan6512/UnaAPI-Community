package compatibilityworker

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/billing"
)

// Verifier 执行受控 canary；它必须自行产出脱敏证据引用，不得返回原始凭据或响应正文。
type Verifier interface {
	Verify(context.Context, billing.CompatibilityCheck) (evidenceRef string, err error)
}

// ReviewEnabled 随机抽取已启用兼容组进行复查。失败关闭该兼容组，成功则刷新证据和检查时间。
func (r Runner) ReviewEnabled(ctx context.Context, limit int, random *rand.Rand) ([]billing.CompatibilityCheck, error) {
	if r.Repository == nil || r.Verifier == nil || limit <= 0 || limit > 100 {
		return nil, errors.New("invalid compatibility review dependencies or limit")
	}
	checks, err := r.Repository.ListCompatibility(ctx, billing.CompatibilityQuery{State: billing.CompatibilityEnabled, Limit: 100})
	if err != nil {
		return nil, fmt.Errorf("list enabled compatibility checks: %w", err)
	}
	if random == nil {
		random = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	random.Shuffle(len(checks), func(i, j int) { checks[i], checks[j] = checks[j], checks[i] })
	if len(checks) > limit {
		checks = checks[:limit]
	}
	results := make([]billing.CompatibilityCheck, 0, len(checks))
	for _, check := range checks {
		evidenceRef, verifyErr := r.Verifier.Verify(ctx, check)
		if verifyErr != nil || evidenceRef == "" {
			failed, transitionErr := r.Repository.TransitionCompatibility(ctx, check.ID, billing.CompatibilityEnabled, billing.CompatibilityFailed, "日常抽样复查失败")
			if transitionErr != nil {
				return results, errors.Join(verifyErr, transitionErr)
			}
			results = append(results, failed)
			continue
		}
		reviewed, reviewErr := r.Repository.RecordCompatibilityReview(ctx, check.ID, billing.CompatibilityEnabled, evidenceRef, "日常抽样复查通过")
		if reviewErr != nil {
			return results, reviewErr
		}
		results = append(results, reviewed)
	}
	return results, nil
}

type Runner struct {
	Repository billing.CompatibilityRepository
	Verifier   Verifier
}

// ScheduleConfig keeps candidate canaries and enabled-model reviews on
// independent cadences so a failing candidate does not postpone drift checks.
type ScheduleConfig struct {
	CandidateBatchSize int
	CandidateInterval  time.Duration
	ReviewSampleSize   int
	ReviewInterval     time.Duration
}

func (c ScheduleConfig) validate() error {
	if c.CandidateBatchSize <= 0 || c.CandidateBatchSize > 100 ||
		c.ReviewSampleSize <= 0 || c.ReviewSampleSize > 100 ||
		c.CandidateInterval <= 0 || c.ReviewInterval <= 0 {
		return errors.New("invalid compatibility worker schedule configuration")
	}
	return nil
}

// CycleReport contains only aggregate outcome counts and is safe to emit in
// operational logs. Evidence references and model responses remain in storage.
type CycleReport struct {
	CandidatesSeen    int
	CandidatesEnabled int
	CandidatesFailed  int
	EnabledReviewed   int
	EnabledFailed     int
}

// RunCandidateBatch processes a bounded candidate page. A verifier failure is
// an expected model outcome after the runner has failed that record closed; a
// repository failure stops the batch because its persistence result is unknown.
func (r Runner) RunCandidateBatch(ctx context.Context, limit int) (CycleReport, error) {
	if r.Repository == nil || r.Verifier == nil || limit <= 0 || limit > 100 {
		return CycleReport{}, errors.New("invalid compatibility candidate batch dependencies or limit")
	}
	candidates, err := r.Repository.ListCompatibility(ctx, billing.CompatibilityQuery{State: billing.CompatibilityCandidate, Limit: limit})
	if err != nil {
		return CycleReport{}, fmt.Errorf("list candidate compatibility checks: %w", err)
	}
	report := CycleReport{CandidatesSeen: len(candidates)}
	for _, candidate := range candidates {
		result, processed, runErr := r.RunOnce(ctx, candidate)
		if runErr != nil && !processed {
			return report, fmt.Errorf("run candidate compatibility check: %w", runErr)
		}
		if !processed {
			continue
		}
		switch result.State {
		case billing.CompatibilityEnabled:
			report.CandidatesEnabled++
		case billing.CompatibilityFailed:
			report.CandidatesFailed++
		default:
			return report, fmt.Errorf("candidate compatibility check finished in unexpected state %q", result.State)
		}
	}
	return report, nil
}

// RunReviewBatch randomly samples enabled compatibility checks and counts
// records that were disabled by a failed review.
func (r Runner) RunReviewBatch(ctx context.Context, limit int, random *rand.Rand) (CycleReport, error) {
	checks, err := r.ReviewEnabled(ctx, limit, random)
	if err != nil {
		return CycleReport{}, fmt.Errorf("review enabled compatibility checks: %w", err)
	}
	report := CycleReport{EnabledReviewed: len(checks)}
	for _, check := range checks {
		if check.State == billing.CompatibilityFailed {
			report.EnabledFailed++
		}
	}
	return report, nil
}

// Run starts the standalone worker loop. Candidate and review timers remain
// separate fault domains; callers can log each aggregate report through
// onCycle. It performs a candidate pass at startup but leaves daily review on
// its configured cadence to avoid an unexpected review burst after restarts.
func (r Runner) Run(ctx context.Context, config ScheduleConfig, random *rand.Rand, onCycle func(CycleReport, error)) error {
	if err := config.validate(); err != nil {
		return err
	}
	if r.Repository == nil || r.Verifier == nil {
		return errors.New("compatibility worker dependencies are required")
	}
	if random == nil {
		random = rand.New(rand.NewSource(time.Now().UnixNano()))
	}
	runCandidates := func() {
		report, err := r.RunCandidateBatch(ctx, config.CandidateBatchSize)
		if onCycle != nil {
			onCycle(report, err)
		}
	}
	runReviews := func() {
		report, err := r.RunReviewBatch(ctx, config.ReviewSampleSize, random)
		if onCycle != nil {
			onCycle(report, err)
		}
	}

	candidateTicker := time.NewTicker(config.CandidateInterval)
	reviewTicker := time.NewTicker(config.ReviewInterval)
	defer candidateTicker.Stop()
	defer reviewTicker.Stop()
	runCandidates()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-candidateTicker.C:
			runCandidates()
		case <-reviewTicker.C:
			runReviews()
		}
	}
}

// RunOnce 处理一条 candidate，返回是否实际处理。状态写回沿用 repository 的乐观状态转换。
func (r Runner) RunOnce(ctx context.Context, check billing.CompatibilityCheck) (billing.CompatibilityCheck, bool, error) {
	if r.Repository == nil || r.Verifier == nil {
		return billing.CompatibilityCheck{}, false, errors.New("compatibility worker dependencies are required")
	}
	if check.State != billing.CompatibilityCandidate {
		return check, false, nil
	}
	if !check.Key.AutomaticallyCanary() {
		return check, false, nil
	}
	canary, err := r.Repository.TransitionCompatibility(ctx, check.ID, billing.CompatibilityCandidate, billing.CompatibilityCanary, "worker 开始受控 canary")
	if err != nil {
		return billing.CompatibilityCheck{}, false, fmt.Errorf("enter canary: %w", err)
	}
	evidenceRef, verifyErr := r.Verifier.Verify(ctx, canary)
	if verifyErr != nil {
		failed, transitionErr := r.Repository.TransitionCompatibility(ctx, canary.ID, billing.CompatibilityCanary, billing.CompatibilityFailed, "canary 失败")
		if transitionErr != nil {
			return billing.CompatibilityCheck{}, false, errors.Join(verifyErr, transitionErr)
		}
		return failed, true, verifyErr
	}
	if evidenceRef == "" {
		failed, transitionErr := r.Repository.TransitionCompatibility(ctx, canary.ID, billing.CompatibilityCanary, billing.CompatibilityFailed, "canary 未提供证据")
		if transitionErr != nil {
			return billing.CompatibilityCheck{}, false, transitionErr
		}
		return failed, true, errors.New("canary verifier returned empty evidence")
	}
	if _, err := r.Repository.RecordCompatibilityReview(ctx, canary.ID, billing.CompatibilityCanary, evidenceRef, "受控 canary 验证通过"); err != nil {
		return billing.CompatibilityCheck{}, false, fmt.Errorf("record canary evidence: %w", err)
	}
	enabled, err := r.Repository.TransitionCompatibility(ctx, canary.ID, billing.CompatibilityCanary, billing.CompatibilityEnabled, "canary 通过："+evidenceRef)
	if err != nil {
		return billing.CompatibilityCheck{}, false, fmt.Errorf("enable canary result: %w", err)
	}
	return enabled, true, nil
}
