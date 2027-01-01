package tilearchive

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	meter           = otel.Meter("github.com/tobilg/neoserver/internal/datasource/tilearchive")
	readDuration, _ = meter.Float64Histogram("neoserver.tile_archive.read.duration", metric.WithUnit("s"))
	readBytes, _    = meter.Int64Counter("neoserver.tile_archive.read.bytes", metric.WithUnit("By"))
	reads, _        = meter.Int64Counter("neoserver.tile_archive.reads")
)

// Bound cardinality independently of the number of sources and requests.
func (r *Reader) observe(ctx context.Context, start time.Time, n int, err error) {
	outcome := "ok"
	if errors.Is(err, ErrEmpty) {
		outcome = "empty"
	} else if err != nil {
		outcome = "error"
	}
	attrs := metric.WithAttributes(attribute.String("archive.type", string(r.kind)), attribute.String("archive.transport", r.transport), attribute.String("archive.outcome", outcome))
	reads.Add(ctx, 1, attrs)
	readDuration.Record(ctx, time.Since(start).Seconds(), attrs)
	if err == nil {
		readBytes.Add(ctx, int64(n), attrs)
	}
}
