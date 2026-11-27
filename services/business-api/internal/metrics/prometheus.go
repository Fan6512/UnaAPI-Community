package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const prometheusContentType = "text/plain; version=0.0.4; charset=utf-8"

// PrometheusHandler 将现有聚合快照转换成私网 Prometheus exposition，不接受用户输入标签。
type PrometheusHandler struct {
	collector        *Collector
	resourceSnapshot ResourceSnapshotProvider
	businessSnapshot BusinessSnapshotProvider
}

func NewPrometheusHandler(collector *Collector, resourceSnapshot ResourceSnapshotProvider, businessSnapshot BusinessSnapshotProvider) *PrometheusHandler {
	return &PrometheusHandler{collector: collector, resourceSnapshot: resourceSnapshot, businessSnapshot: businessSnapshot}
}

func (h *PrometheusHandler) RegisterRoutes(router gin.IRoutes) {
	router.GET("/metrics", h.snapshot)
}

func (h *PrometheusHandler) snapshot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Type", prometheusContentType)
	var output strings.Builder
	writeMetricHeader(&output, "unaapi_business_build_info", "Business API metrics endpoint availability.", "gauge")
	writeMetricSample(&output, "unaapi_business_build_info", nil, 1)

	writeRequestMetrics(&output, h.collector.Snapshot())
	if h.resourceSnapshot != nil {
		writeResourceMetrics(&output, h.resourceSnapshot())
	}

	snapshotSuccess := float64(0)
	if h.businessSnapshot != nil {
		if snapshot, err := h.businessSnapshot(c.Request.Context()); err == nil {
			snapshotSuccess = 1
			writeBusinessMetrics(&output, snapshot)
		}
	}
	writeMetricHeader(&output, "unaapi_business_snapshot_success", "Whether the latest persisted business-state snapshot succeeded.", "gauge")
	writeMetricSample(&output, "unaapi_business_snapshot_success", nil, snapshotSuccess)
	c.Data(http.StatusOK, prometheusContentType, []byte(output.String()))
}

func writeRequestMetrics(output *strings.Builder, snapshots map[string]Snapshot) {
	definitions := []struct {
		name     string
		help     string
		typeName string
		value    func(Snapshot) float64
	}{
		{"unaapi_business_http_requests_total", "Observed Business API requests by Gin route template.", "counter", func(value Snapshot) float64 { return float64(value.Requests) }},
		{"unaapi_business_http_errors_total", "Observed Business API 5xx responses by Gin route template.", "counter", func(value Snapshot) float64 { return float64(value.Errors) }},
		{"unaapi_business_http_request_duration_seconds_sum", "Accumulated Business API request duration by Gin route template.", "counter", func(value Snapshot) float64 { return float64(value.TotalNanos) / 1e9 }},
		{"unaapi_business_http_request_duration_seconds_max", "Maximum observed Business API request duration by Gin route template.", "gauge", func(value Snapshot) float64 { return float64(value.MaxNanos) / 1e9 }},
	}
	routes := make([]string, 0, len(snapshots))
	for route := range snapshots {
		routes = append(routes, route)
	}
	sort.Strings(routes)
	for _, definition := range definitions {
		writeMetricHeader(output, definition.name, definition.help, definition.typeName)
		for _, route := range routes {
			writeMetricSample(output, definition.name, map[string]string{"route": route}, definition.value(snapshots[route]))
		}
	}
}

func writeResourceMetrics(output *strings.Builder, snapshot ResourceSnapshot) {
	writeGauge(output, "unaapi_business_goroutines", "Current Business API goroutine count.", float64(snapshot.Goroutines))
	writeGauge(output, "unaapi_business_heap_alloc_bytes", "Current Business API allocated heap bytes.", float64(snapshot.HeapAllocBytes))
	writeGauge(output, "unaapi_business_heap_inuse_bytes", "Current Business API in-use heap bytes.", float64(snapshot.HeapInUseBytes))
	writeGauge(output, "unaapi_business_system_bytes", "Current Business API runtime system bytes.", float64(snapshot.SystemBytes))
	if snapshot.MySQLConnection == nil {
		return
	}
	pool := snapshot.MySQLConnection
	writeGauge(output, "unaapi_business_mysql_open_connections", "Current Business API MySQL open connections.", float64(pool.OpenConnections))
	writeGauge(output, "unaapi_business_mysql_inuse_connections", "Current Business API MySQL in-use connections.", float64(pool.InUse))
	writeGauge(output, "unaapi_business_mysql_wait_total", "Business API MySQL connection waits.", float64(pool.WaitCount))
}

func writeBusinessMetrics(output *strings.Builder, snapshot BusinessSnapshot) {
	writeGauge(output, "unaapi_billing_unbilled_requests", "Current number of request logs awaiting settlement.", float64(snapshot.UnbilledRequests))
	writeGauge(output, "unaapi_billing_oldest_unbilled_age_seconds", "Age of the oldest request log awaiting settlement.", float64(snapshot.OldestUnbilledAgeSeconds))
	writeGauge(output, "unaapi_billing_ingest_holds", "Current unresolved billing ingest holds.", float64(snapshot.IngestHolds))
	writeGauge(output, "unaapi_billing_ingest_dead_letters", "Current billing ingest dead letters.", float64(snapshot.IngestDeadLetters))
	writeGauge(output, "unaapi_payment_paid_uncredited_orders", "Current paid payment orders not yet credited.", float64(snapshot.PaidUncreditedOrders))
	writeGauge(output, "unaapi_payment_oldest_paid_uncredited_age_seconds", "Age of the oldest paid payment order not yet credited.", float64(snapshot.OldestPaidUncreditedAgeSeconds))
	writeGauge(output, "unaapi_outbox_pending_events", "Current pending, processing, or retry outbox events.", float64(snapshot.OutboxPending))
	writeGauge(output, "unaapi_outbox_oldest_pending_age_seconds", "Age of the oldest pending, processing, or retry outbox event.", float64(snapshot.OldestOutboxPendingAgeSeconds))
	writeGauge(output, "unaapi_outbox_dead_letter_events", "Current dead-letter outbox events.", float64(snapshot.OutboxDeadLetters))
	writeGauge(output, "unaapi_channel_mirror_drift", "Current active channel mappings whose mirror has not converged.", float64(snapshot.ChannelMirrorDrift))
	writeGauge(output, "unaapi_channel_oldest_mirror_drift_age_seconds", "Age of the oldest active unconverged channel mapping.", float64(snapshot.OldestChannelMirrorDriftAgeSeconds))
	writeGauge(output, "unaapi_billing_ingest_last_success_age_seconds", "Age of the latest successful billing ingest, or -1 when never initialized.", float64(snapshot.IngestLastSuccessAgeSeconds))
	writeGauge(output, "unaapi_referral_incomplete_settlements", "Worker-eligible referral daily settlements that are absent or incomplete.", float64(snapshot.ReferralIncomplete))
	writeGauge(output, "unaapi_referral_oldest_incomplete_age_seconds", "Age since the oldest incomplete referral business date became eligible.", float64(snapshot.OldestReferralIncompleteAgeSeconds))
	writeGauge(output, "unaapi_referral_previous_day_incomplete_after_0030", "Previous Asia/Shanghai business-day settlements incomplete at or after 00:30.", float64(snapshot.PreviousDayIncompleteAfter0030))
	writeGauge(output, "unaapi_referral_retry_backlog", "Referral daily settlements in retryable_failed state.", float64(snapshot.ReferralRetryBacklog))
	writeGauge(output, "unaapi_referral_oldest_retry_age_seconds", "Age of the oldest retryable referral daily settlement.", float64(snapshot.OldestReferralRetryAgeSeconds))
	writeGauge(output, "unaapi_referral_manual_review", "Referral daily settlements awaiting manual review.", float64(snapshot.ReferralManualReview))
	writeCounter(output, "unaapi_referral_manual_review_total", "Distinct referral daily settlements ever recorded for manual review.", float64(snapshot.ReferralManualReviewTotal))
	writeGauge(output, "unaapi_wallet_invariant_failures", "Rows violating persisted wallet source and payment-fund conservation facts.", float64(snapshot.WalletInvariantFailures))
}

func writeGauge(output *strings.Builder, name, help string, value float64) {
	writeMetricHeader(output, name, help, "gauge")
	writeMetricSample(output, name, nil, value)
}

func writeCounter(output *strings.Builder, name, help string, value float64) {
	writeMetricHeader(output, name, help, "counter")
	writeMetricSample(output, name, nil, value)
}

func writeMetricHeader(output *strings.Builder, name, help, typeName string) {
	fmt.Fprintf(output, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typeName)
}

func writeMetricSample(output *strings.Builder, name string, labels map[string]string, value float64) {
	output.WriteString(name)
	if len(labels) > 0 {
		keys := make([]string, 0, len(labels))
		for key := range labels {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		output.WriteByte('{')
		for index, key := range keys {
			if index > 0 {
				output.WriteByte(',')
			}
			fmt.Fprintf(output, `%s="%s"`, key, escapePrometheusLabel(labels[key]))
		}
		output.WriteByte('}')
	}
	output.WriteByte(' ')
	output.WriteString(strconv.FormatFloat(value, 'g', -1, 64))
	output.WriteByte('\n')
}

func escapePrometheusLabel(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	return strings.ReplaceAll(value, `"`, `\"`)
}
