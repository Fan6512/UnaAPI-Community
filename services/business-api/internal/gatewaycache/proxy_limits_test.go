package gatewaycache

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

func TestProxyClientIPRateBucketsAndUntrustedHeader(t *testing.T) {
	for _, trust := range []bool{false, true} {
		L := lua.NewState()
		func() {
			defer L.Close()
			env := L.GetGlobal("os").(*lua.LTable)
			L.SetField(env, "getenv", L.NewFunction(func(L *lua.LState) int {
				switch L.CheckString(1) {
				case "UNA_GATEWAY_TRUST_PROXY_CLIENT_IP":
					if trust {
						L.Push(lua.LString("true"))
					} else {
						L.Push(lua.LString("false"))
					}
				case "UNA_GATEWAY_IP_RATE_LIMIT":
					L.Push(lua.LString("1"))
				default:
					L.Push(lua.LNil)
				}
				return 1
			}))
			// 同一代理连接，不同真实客户端必须分桶；不信任时伪造头不得换桶。
			if err := L.DoString(`
local counts = {}
local headers = {}
ngx = {var={remote_addr="172.18.0.1"}, time=function() return 100 end,
  req={get_headers=function() return headers end}, shared={una_gateway_limits={
    incr=function(self,key,delta,init,ttl) counts[key]=(counts[key] or init or 0)+delta; return counts[key] end}}}
set_ip = function(ip) headers["x-real-ip"]=ip end
`); err != nil {
				t.Fatal(err)
			}
			fn, err := L.LoadFile(filepath.Join("..", "..", "..", "..", "deploy", "openresty", "lua", "gateway_limits.lua"))
			if err != nil {
				t.Fatal(err)
			}
			if err = L.CallByParam(lua.P{Fn: fn, NRet: 1, Protect: true}); err != nil {
				t.Fatal(err)
			}
			module := L.Get(-1)
			L.Pop(1)
			check := func(ip string) lua.LValue {
				t.Helper()
				if err := L.CallByParam(lua.P{Fn: L.GetGlobal("set_ip"), Protect: true}, lua.LString(ip)); err != nil {
					t.Fatal(err)
				}
				if err := L.CallByParam(lua.P{Fn: L.GetField(module, "check_ip_rate"), NRet: 3, Protect: true}); err != nil {
					t.Fatal(err)
				}
				result := L.Get(-3)
				L.Pop(3)
				return result
			}
			if check("198.51.100.1") != lua.LTrue {
				t.Fatal("first request blocked")
			}
			want := lua.LFalse
			if trust {
				want = lua.LTrue
			}
			if got := check("198.51.100.2"); got != want {
				t.Fatalf("trust=%v second bucket=%v", trust, got)
			}
			if check("198.51.100.1") != lua.LFalse {
				t.Fatal("same client evaded rate limit")
			}
			if trust && check("") != lua.LNil {
				t.Fatal("trusted proxy missing identity was accepted")
			}
		}()
	}
}

func TestRuntimeProxyConfigCarriesSanitizedIdentityToLua(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "deploy")
	read := func(path string) string {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(root, path))
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	compose := read("openresty/production/docker-compose.runtime.yml")
	if !strings.Contains(compose, `UNA_GATEWAY_TRUST_PROXY_CLIENT_IP: "true"`) || !strings.Contains(compose, `127.0.0.1:18081:8080`) {
		t.Fatal("trusted edge topology changed")
	}
	if !strings.Contains(read("openresty/nginx.production.conf"), "env UNA_GATEWAY_TRUST_PROXY_CLIENT_IP;") {
		t.Fatal("nginx strips proxy trust environment")
	}
	edge := read("nginx-unaapi.com.conf")
	start := strings.Index(edge, "location ^~ /v1/ {")
	if start < 0 {
		t.Fatal("missing edge route")
	}
	end := strings.Index(edge[start:], "\n    }")
	if end < 0 {
		t.Fatal("missing edge route end")
	}
	route := edge[start : start+end]
	if !strings.Contains(route, "proxy_set_header X-Real-IP $remote_addr;") || !strings.Contains(route, "proxy_pass http://127.0.0.1:18081;") {
		t.Fatal("edge must overwrite caller header before trusted loopback hop")
	}
}
