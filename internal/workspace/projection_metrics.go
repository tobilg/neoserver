package workspace

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Only fixed operation and outcome labels are recorded. Projection names,
// source identifiers and user-provided strings never become metric labels.
var (
	projectionMeter      = otel.Meter("github.com/tobilg/neoserver/projection")
	projectionChecks, _  = projectionMeter.Int64Counter("neoserver.projection.checks")
	projectionSeconds, _ = projectionMeter.Float64Histogram("neoserver.projection.duration", metric.WithUnit("s"))
)

func observeProjection(ctx context.Context, start time.Time, op string) {
	projectionSeconds.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attribute.String("operation", op)))
}
func countProjection(ctx context.Context, reason string, hit bool) {
	outcome := "verified"
	if reason != "" {
		outcome = "unavailable"
	}
	projectionChecks.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome), attribute.Bool("cache.hit", hit)))
}
