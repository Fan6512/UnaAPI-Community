package usercache

import (
	"context"
	"testing"
)

type sourceStub struct{ pages [][]Snapshot }
func (s *sourceStub) ListUserSnapshots(_ context.Context, _ string, _ int) ([]Snapshot,error){ if len(s.pages)==0{return nil,nil}; page:=s.pages[0]; s.pages=s.pages[1:]; return page,nil }
type storeStub struct{ snapshots []Snapshot }
func (s *storeStub) Apply(_ context.Context, snapshot Snapshot, _ string)(Outcome,error){ s.snapshots=append(s.snapshots,snapshot); return OutcomeApplied,nil }

func TestValidateUserGatewayState(t *testing.T){
	valid:=Snapshot{UserID:"0123456789abcdef0123456789abcdef",Status:"active",ProvisioningStatus:"token_pending",Version:1}
	if err:=Validate(valid); err!=nil { t.Fatal(err) }
	for _, mutate:=range []func(*Snapshot){
		func(v *Snapshot){v.Status="banned"},
		func(v *Snapshot){v.ProvisioningStatus="unknown"},
		func(v *Snapshot){v.Version=0},
	}{ item:=valid; mutate(&item); if err:=Validate(item); err!=ErrInvalidSnapshot { t.Fatalf("expected invalid snapshot, got %v for %+v",err,item) } }
}

func TestReconcilerPagesAllUsers(t *testing.T){
	source:=&sourceStub{pages:[][]Snapshot{{{UserID:"a",Status:"active",ProvisioningStatus:"ready",Version:1}},{{UserID:"b",Status:"suspended",ProvisioningStatus:"failed",Version:2}}}}
	store:=&storeStub{}
	count,err:=(Reconciler{Source:source,Store:store,PageSize:1}).RunOnce(context.Background())
	if err!=nil || count!=2 || len(store.snapshots)!=2 { t.Fatalf("count=%d snapshots=%d err=%v",count,len(store.snapshots),err) }
}