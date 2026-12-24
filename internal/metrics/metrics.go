// Package metrics defines the Prometheus metrics exposed by notify-hub.
package metrics

import "github.com/prometheus/client_golang/prometheus"

var (
	HTTPRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "notify_hub",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests by method, route and status.",
		},
		[]string{"method", "route", "status"},
	)

	HTTPRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "notify_hub",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency by method and route.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"method", "route"},
	)

	NotificationsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "notify_hub",
			Name:      "notifications_total",
			Help:      "Completed notifications by final status.",
		},
		[]string{"status"},
	)

	DeliveriesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "notify_hub",
			Name:      "deliveries_total",
			Help:      "Channel delivery attempts by channel type and result.",
		},
		[]string{"type", "status"},
	)

	DeliveriesInFlight = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "notify_hub",
			Name:      "deliveries_in_flight",
			Help:      "Channel deliveries currently being attempted.",
		},
	)

	DeliveriesSkippedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "notify_hub",
			Name:      "deliveries_skipped_total",
			Help:      "Route deliveries skipped by channel type and reason.",
		},
		[]string{"type", "reason"},
	)

	NotificationRetriesTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "notify_hub",
			Name:      "notification_retries_total",
			Help:      "Manual notification retries by final status.",
		},
		[]string{"status"},
	)
)

func init() {
	prometheus.MustRegister(
		HTTPRequestsTotal,
		HTTPRequestDuration,
		NotificationsTotal,
		DeliveriesTotal,
		DeliveriesInFlight,
		DeliveriesSkippedTotal,
		NotificationRetriesTotal,
	)
}
