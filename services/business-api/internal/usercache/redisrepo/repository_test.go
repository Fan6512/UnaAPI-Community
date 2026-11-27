package redisrepo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestApplyVersionedUserGatewayState(t *testing.T){
	server:=miniredis.RunT(t)
	client:=redis.NewClient(&redis.Options{Addr:server.Addr()})
	repo:=New(client,"una:user_status:",30*time.Second)
	ctx:=context.Background()
	base:=usercache.Snapshot{UserID:"user-1",Status:"active",ProvisioningStatus:"ready",Version:9007199254740992}
	outcome,err:=repo.Apply(ctx,base,"event-1"); if err!=nil || outcome!=usercache.OutcomeApplied { t.Fatalf("apply: %v %v",outcome,err) }
	newer:=base; newer.Status="suspended"; newer.Version=9007199254740993
	outcome,err=repo.Apply(ctx,newer,"event-2"); if err!=nil || outcome!=usercache.OutcomeApplied { t.Fatalf("newer: %v %v",outcome,err) }
	outcome,err=repo.Apply(ctx,base,"old"); if err!=nil || outcome!=usercache.OutcomeStale { t.Fatalf("stale: %v %v",outcome,err) }
	outcome,err=repo.Apply(ctx,newer,"replay"); if err!=nil || outcome!=usercache.OutcomeReplay { t.Fatalf("replay: %v %v",outcome,err) }
	conflict:=newer; conflict.Status="closed"
	if _,err=repo.Apply(ctx,conflict,"conflict"); !errors.Is(err,usercache.ErrVersionConflict){ t.Fatalf("expected conflict, got %v",err) }
	values,err:=client.HMGet(ctx,repo.Key("user-1"),"status","version").Result(); if err!=nil || values[0]!="suspended" || values[1]!="9007199254740993" { t.Fatalf("unexpected values: %#v err=%v",values,err) }
}