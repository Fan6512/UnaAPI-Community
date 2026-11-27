package payment

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

type outflowRepoStub struct {
	mu      sync.Mutex
	item    Outflow
	claimed int
	resolve int
}

func (r *outflowRepoStub) ReserveOutflow(_ context.Context, item Outflow) (Outflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.item.ID != "" && !SameOutflow(r.item, item) {
		return Outflow{}, wallet.ErrIdempotencyConflict
	}
	if r.item.ID == "" {
		r.item = item
	}
	return r.item, nil
}

func (r *outflowRepoStub) GetOutflow(_ context.Context, id string) (Outflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.item.ID != id {
		return Outflow{}, ErrOrderNotFound
	}
	return r.item, nil
}

func (r *outflowRepoStub) ClaimOutflow(_ context.Context, id string, at time.Time) (Outflow, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.item.ID != id {
		return Outflow{}, false, ErrOrderNotFound
	}
	if r.item.State != OutflowReserved {
		return r.item, false, nil
	}
	r.item.State = OutflowUnknown
	r.item.UpdatedAt = at
	r.claimed++
	return r.item, true, nil
}

func (r *outflowRepoStub) ResolveOutflow(_ context.Context, id string, result OutflowResult, at time.Time) (Outflow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.item.ID != id {
		return Outflow{}, ErrOrderNotFound
	}
	if err := ValidateOutflowResult(r.item, result); err != nil {
		return Outflow{}, err
	}
	if result.Status == OutflowResultSucceeded {
		r.item.State = OutflowSucceeded
	} else if result.Status == OutflowResultDefinitivelyFailed {
		r.item.State = OutflowFailed
	} else {
		return Outflow{}, ErrValidation
	}
	r.item.UpdatedAt = at
	r.resolve++
	return r.item, nil
}

func (r *outflowRepoStub) snapshot() (Outflow, int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.item, r.claimed, r.resolve
}

type outflowGatewayStub struct {
	mu                 sync.Mutex
	submitCalls        int
	queryCalls         int
	submitResult       OutflowResult
	queryResult        OutflowResult
	supportsIdempotent bool
	submitStarted      chan struct{}
	allowSubmitEnd     chan struct{}
}

func (g *outflowGatewayStub) Submit(context.Context, Outflow) (OutflowResult, error) {
	g.mu.Lock()
	g.submitCalls++
	started, release := g.submitStarted, g.allowSubmitEnd
	result := g.submitResult
	g.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return result, nil
}

func (g *outflowGatewayStub) Query(context.Context, Outflow) (OutflowResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.queryCalls++
	return g.queryResult, nil
}

func (g *outflowGatewayStub) SupportsIdempotentSubmit() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.supportsIdempotent
}

func (g *outflowGatewayStub) calls() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.submitCalls, g.queryCalls
}

func testOutflow() Outflow {
	at := time.Date(2026, 9, 12, 1, 2, 3, 0, time.UTC)
	return Outflow{
		ID: "outflow-1", UserID: "user-1", Kind: OutflowRefund, OrderID: "order-1", Amount: 10000,
		PaymentChannel: ChannelAlipayMain, PaymentMethod: MethodAlipay, PaymentOrderNo: "pay-order-1", PaymentTransactionID: "pay-tx-1",
		State: OutflowReserved, CreatedAt: at, UpdatedAt: at,
	}
}

func resultFor(o Outflow, status OutflowResultStatus) OutflowResult {
	return ResultForOutflow(o, status)
}

func TestOutflowUnknownResultIsQueriedBeforeResolution(t *testing.T) {
	o := testOutflow()
	repo := &outflowRepoStub{item: o}
	gateway := &outflowGatewayStub{
		submitResult: resultFor(o, OutflowResultPending),
		queryResult:  resultFor(o, OutflowResultSucceeded),
	}
	service, err := NewOutflowService(repo, gateway)
	if err != nil {
		t.Fatal(err)
	}

	first, err := service.Process(context.Background(), o.ID)
	if err != nil || first.State != OutflowUnknown {
		t.Fatalf("first process=%+v err=%v", first, err)
	}
	second, err := service.Process(context.Background(), o.ID)
	if err != nil || second.State != OutflowSucceeded {
		t.Fatalf("recovery process=%+v err=%v", second, err)
	}

	submitCalls, queryCalls := gateway.calls()
	if submitCalls != 1 || queryCalls != 1 {
		t.Fatalf("gateway calls submit=%d query=%d", submitCalls, queryCalls)
	}
	_, claimed, resolved := repo.snapshot()
	if claimed != 1 || resolved != 1 {
		t.Fatalf("repository transitions claimed=%d resolved=%d", claimed, resolved)
	}
}

func TestOutflowNotFoundWithoutIdempotentSubmitRequiresManualReview(t *testing.T) {
	o := testOutflow()
	o.State = OutflowUnknown
	repo := &outflowRepoStub{item: o}
	gateway := &outflowGatewayStub{queryResult: resultFor(o, OutflowResultNotFound)}
	service, err := NewOutflowService(repo, gateway)
	if err != nil {
		t.Fatal(err)
	}

	got, err := service.Process(context.Background(), o.ID)
	if !errors.Is(err, ErrOutflowManualReview) {
		t.Fatalf("err=%v, want ErrOutflowManualReview", err)
	}
	if got.State != OutflowUnknown {
		t.Fatalf("state=%s, want unknown", got.State)
	}
	submitCalls, queryCalls := gateway.calls()
	if submitCalls != 0 || queryCalls != 1 {
		t.Fatalf("gateway calls submit=%d query=%d, want 0/1", submitCalls, queryCalls)
	}
	_, _, resolved := repo.snapshot()
	if resolved != 0 {
		t.Fatalf("resolved=%d, want 0 while frozen", resolved)
	}
}

func TestOutflowNotFoundWithIdempotentSubmitReusesSameRequestID(t *testing.T) {
	o := testOutflow()
	o.State = OutflowUnknown
	repo := &outflowRepoStub{item: o}
	gateway := &outflowGatewayStub{
		queryResult:        resultFor(o, OutflowResultNotFound),
		submitResult:       resultFor(o, OutflowResultSucceeded),
		supportsIdempotent: true,
	}
	service, err := NewOutflowService(repo, gateway)
	if err != nil {
		t.Fatal(err)
	}

	got, err := service.Process(context.Background(), o.ID)
	if err != nil || got.State != OutflowSucceeded {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	submitCalls, queryCalls := gateway.calls()
	if submitCalls != 1 || queryCalls != 1 {
		t.Fatalf("gateway calls submit=%d query=%d, want 1/1", submitCalls, queryCalls)
	}
	_, _, resolved := repo.snapshot()
	if resolved != 1 {
		t.Fatalf("resolved=%d, want 1", resolved)
	}
}

func TestOutflowRejectsMismatchedGatewayIdentityOrAmount(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*OutflowResult)
	}{
		{name: "request id", mutate: func(r *OutflowResult) { r.RequestID = "other-outflow" }},
		{name: "amount", mutate: func(r *OutflowResult) { r.Amount++ }},
		{name: "order", mutate: func(r *OutflowResult) { r.OrderID = "other-order" }},
		{name: "payment transaction", mutate: func(r *OutflowResult) { r.PaymentTransactionID = "other-tx" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := testOutflow()
			o.State = OutflowUnknown
			result := resultFor(o, OutflowResultSucceeded)
			tt.mutate(&result)
			repo := &outflowRepoStub{item: o}
			gateway := &outflowGatewayStub{queryResult: result}
			service, err := NewOutflowService(repo, gateway)
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.Process(context.Background(), o.ID)
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("err=%v, want ErrValidation", err)
			}
			if got.State != OutflowUnknown {
				t.Fatalf("state=%s, want unknown", got.State)
			}
			_, _, resolved := repo.snapshot()
			if resolved != 0 {
				t.Fatalf("resolved=%d, want 0", resolved)
			}
		})
	}
}

func TestOutflowRejectsClientSuppliedOriginalPaymentSnapshot(t *testing.T) {
	fields := []struct {
		name   string
		mutate func(*Outflow)
	}{
		{name: "payment method", mutate: func(o *Outflow) { o.PaymentMethod = MethodAlipay }},
		{name: "payment order", mutate: func(o *Outflow) { o.PaymentOrderNo = "client-order" }},
		{name: "payment transaction", mutate: func(o *Outflow) { o.PaymentTransactionID = "client-tx" }},
	}
	for _, field := range fields {
		t.Run(field.name, func(t *testing.T) {
			request := testOutflow()
			request.PaymentMethod = ""
			request.PaymentOrderNo = ""
			request.PaymentTransactionID = ""
			field.mutate(&request)
			if err := ValidateOutflow(request); !errors.Is(err, ErrValidation) {
				t.Fatalf("err=%v, want ErrValidation", err)
			}
		})
	}
}

func TestOutflowConcurrentWorkersSubmitOnlyOnce(t *testing.T) {
	o := testOutflow()
	repo := &outflowRepoStub{item: o}
	started := make(chan struct{})
	release := make(chan struct{})
	gateway := &outflowGatewayStub{
		submitResult:   resultFor(o, OutflowResultPending),
		queryResult:    resultFor(o, OutflowResultPending),
		submitStarted:  started,
		allowSubmitEnd: release,
	}
	service, err := NewOutflowService(repo, gateway)
	if err != nil {
		t.Fatal(err)
	}

	results := make(chan error, 2)
	go func() {
		_, processErr := service.Process(context.Background(), o.ID)
		results <- processErr
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first worker did not submit")
	}
	go func() {
		_, processErr := service.Process(context.Background(), o.ID)
		results <- processErr
	}()
	if err := <-results; err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-results; err != nil {
		t.Fatal(err)
	}

	submitCalls, queryCalls := gateway.calls()
	if submitCalls != 1 || queryCalls != 1 {
		t.Fatalf("gateway calls submit=%d query=%d", submitCalls, queryCalls)
	}
	_, claimed, _ := repo.snapshot()
	if claimed != 1 {
		t.Fatalf("concurrent claim count=%d", claimed)
	}
}
