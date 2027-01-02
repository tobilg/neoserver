package vectorfile

import (
	"context"
	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
)

func (ds *DataSource) VerifyProjection(ctx context.Context, p projection.Probe) (string, error) {
	return datasource.VerifyDuckDBProjection(ctx, ds.db, p)
}
