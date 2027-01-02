package postgis

import (
	"context"
	"fmt"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/sqlutil"
)

// Parse and validate once in the writer's transaction. Bind the resulting
// EWKB to the mutation so no invalid geometry reaches triggers and updates
// with several matching rows still perform a single coordinate conversion.
func checkedGeometry(ctx context.Context, exec writeExecutor, gml string, inputSRID, targetSRID int) ([]byte, error) {
	if inputSRID == 0 {
		inputSRID = targetSRID
	}
	const check = `WITH parsed AS MATERIALIZED (
 SELECT ST_GeomFromGML($1::text, $2::integer) AS g
 ), projected AS MATERIALIZED (
 SELECT ST_Transform(g, $3::integer) AS g FROM parsed WHERE ST_SRID(g) = $2
 )
 SELECT ST_AsEWKB(g) FROM projected
 WHERE NOT ST_IsEmpty(g) AND ST_IsValid(g)
 AND NOT EXISTS (
   SELECT 1 FROM ST_DumpPoints(g) p
   WHERE NOT (abs(ST_X(p.geom)) < 'Infinity'::float8
          AND abs(ST_Y(p.geom)) < 'Infinity'::float8
          AND abs(coalesce(ST_Z(p.geom),0)) < 'Infinity'::float8)
 )`
	var ewkb []byte
	if err := exec.QueryRow(ctx, check, gml, inputSRID, targetSRID).Scan(&ewkb); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("invalid GML geometry or failed coordinate conversion to EPSG:%d", targetSRID)
	}
	return ewkb, nil
}

func mutationIDs(ctx context.Context, exec writeExecutor, info *datasource.LayerInfo, statement string, args []interface{}) ([]string, error) {
	if info.IDColumn == "" {
		return nil, fmt.Errorf("transactional mutations require a stable ID column")
	}
	rows, err := exec.Query(ctx, statement+" RETURNING "+sqlutil.QuoteIdent(info.IDColumn)+"::text", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (w *transactionWriter) GetLayerInfo(ctx context.Context, layer string) (*datasource.LayerInfo, error) {
	return w.ds.getLayerInfo(ctx, w.tx, layer)
}
func (w *transactionWriter) UpdateReturning(ctx context.Context, layer string, properties map[string]interface{}, filter string, args []interface{}) ([]string, error) {
	return w.ds.update(ctx, w.tx, layer, properties, filter, args)
}
func (w *transactionWriter) DeleteReturning(ctx context.Context, layer, filter string, args []interface{}) ([]string, error) {
	return w.ds.delete(ctx, w.tx, layer, filter, args)
}

var _ datasource.ReturningFeatureWriter = (*transactionWriter)(nil)
