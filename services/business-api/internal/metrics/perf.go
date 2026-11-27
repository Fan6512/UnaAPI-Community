// 本文件参考 NewAPI pkg/perf_metrics/，仅实现 UnaAPI 进程内采集，不复用其存储模型。
package metrics

import (
	"context"
	"database/sql"
	"runtime"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Snapshot 是进程内热桶快照；持久化和 Prometheus 暴露由上层决定。
type Snapshot struct {
	Requests       uint64  `json:"requests"`
	Errors         uint64  `json:"errors"`
	TotalNanos     uint64  `json:"total_nanos"`
	MaxNanos       uint64  `json:"max_nanos"`
	TTFTTotalNanos uint64  `json:"ttft_total_nanos"`
	TTFTMaxNanos   uint64  `json:"ttft_max_nanos"`
	OutputTokens   uint64  `json:"output_tokens"`
	ThroughputTPS  float64 `json:"throughput_tps"`
}

// ResourceSnapshot 只包含进程与连接池的聚合数值，不包含 DSN、SQL 或请求明细。
type ResourceSnapshot struct {
	Goroutines      int                `json:"goroutines"`
	HeapAllocBytes  uint64             `json:"heap_alloc_bytes"`
	HeapInUseBytes  uint64             `json:"heap_inuse_bytes"`
	SystemBytes     uint64             `json:"system_bytes"`
	MySQLConnection *MySQLPoolSnapshot `json:"mysql_connection_pool,omitempty"`
}

// MySQLPoolSnapshot 对应 sql.DBStats 中可用于容量判断的连接池聚合数据。
type MySQLPoolSnapshot struct {
	MaxOpenConnections int   `json:"max_open_connections"`
	OpenConnections    int   `json:"open_connections"`
	InUse              int   `json:"in_use"`
	Idle               int   `json:"idle"`
	WaitCount          int64 `json:"wait_count"`
	WaitDurationNanos  int64 `json:"wait_duration_nanos"`
}

// ResourceSnapshotProvider 让 HTTP 层只依赖匿名化快照，而不持有存储连接。
type ResourceSnapshotProvider func() ResourceSnapshot

// NewResourceSnapshotProvider 构造一次读取一个资源快照的函数；db 为 nil 时省略连接池字段。
func NewResourceSnapshotProvider(db *sql.DB) ResourceSnapshotProvider {
	return func() ResourceSnapshot {
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		snapshot := ResourceSnapshot{
			Goroutines:     runtime.NumGoroutine(),
			HeapAllocBytes: memory.HeapAlloc,
			HeapInUseBytes: memory.HeapInuse,
			SystemBytes:    memory.Sys,
		}
		if db == nil {
			return snapshot
		}
		stats := db.Stats()
		snapshot.MySQLConnection = &MySQLPoolSnapshot{
			MaxOpenConnections: stats.MaxOpenConnections,
			OpenConnections:    stats.OpenConnections,
			InUse:              stats.InUse,
			Idle:               stats.Idle,
			WaitCount:          stats.WaitCount,
			WaitDurationNanos:  stats.WaitDuration.Nanoseconds(),
		}
		return snapshot
	}
}

type Collector struct {
	mu      sync.Mutex
	byRoute map[string]Snapshot
}

func NewCollector() *Collector { return &Collector{byRoute: make(map[string]Snapshot)} }

func (c *Collector) Observe(route string, status int, elapsed time.Duration) {
	c.ObserveUsage(route, status, elapsed, 0, 0)
}

// ObserveUsage 记录请求性能和用量；TTFT 为首 token 延迟，TPS 为聚合输出吞吐。
// 旧调用方可继续使用 Observe，此方法用于网关/计费链路提供已解析的 usage。
func (c *Collector) ObserveUsage(route string, status int, elapsed, ttft time.Duration, outputTokens uint64) {
	if c == nil {
		return
	}
	if route == "" {
		route = "unknown"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	value := c.byRoute[route]
	value.Requests++
	if status >= 500 {
		value.Errors++
	}
	nanos := uint64(elapsed)
	value.TotalNanos += nanos
	if nanos > value.MaxNanos {
		value.MaxNanos = nanos
	}
	if ttft > 0 {
		ttftNanos := uint64(ttft)
		value.TTFTTotalNanos += ttftNanos
		if ttftNanos > value.TTFTMaxNanos {
			value.TTFTMaxNanos = ttftNanos
		}
	}
	value.OutputTokens += outputTokens
	if value.TotalNanos > 0 {
		value.ThroughputTPS = float64(value.OutputTokens) / (float64(value.TotalNanos) / float64(time.Second))
	}
	c.byRoute[route] = value
}

func (c *Collector) Snapshot() map[string]Snapshot {
	out := make(map[string]Snapshot)
	if c == nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, value := range c.byRoute {
		out[key] = value
	}
	return out
}

func (c *Collector) Middleware() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		started := time.Now()
		ctx.Next()
		c.Observe(ctx.FullPath(), ctx.Writer.Status(), time.Since(started))
	}
}

// ObserveContext is useful to workers which do not run through Gin.
func (c *Collector) ObserveContext(_ context.Context, name string, err error, elapsed time.Duration) {
	status := 200
	if err != nil {
		status = 500
	}
	c.Observe(name, status, elapsed)
}
