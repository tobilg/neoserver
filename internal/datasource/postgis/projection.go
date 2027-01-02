package postgis

import (
	"context"
	"errors"

	"github.com/tobilg/neoserver/internal/datasource"
	"github.com/tobilg/neoserver/internal/projection"
)

func (ds *DataSource) VerifyProjection(ctx context.Context, p projection.Probe) (string, error) {
	if p.Coverage {
		return datasource.VerifyRasterProjection(ctx, p)
	}
	return datasource.CheckProjection(ctx, p, func(ctx context.Context, src, dst int, points [][2]float64) (string, [][2]float64, error) {
		xs, ys := make([]float64, len(points)), make([]float64, len(points))
		for i, pt := range points {
			xs[i], ys[i] = pt[0], pt[1]
		}
		rows, err := ds.pool.Query(ctx, `SELECT postgis_full_version(),ST_X(pt),ST_Y(pt)
 FROM (SELECT i,ST_Transform(ST_SetSRID(ST_MakePoint(x,y),$3::integer),$4::integer) pt
 FROM unnest($1::float8[],$2::float8[]) WITH ORDINALITY AS inputs(x,y,i)) AS controls ORDER BY i`, xs, ys, src, dst)
		if err != nil {
			return "", nil, errors.New("PostGIS cannot transform projection controls")
		}
		defer rows.Close()
		var version string
		var out [][2]float64
		for rows.Next() {
			var pt [2]float64
			if err := rows.Scan(&version, &pt[0], &pt[1]); err != nil {
				return "", nil, errors.New("invalid PostGIS projection control result")
			}
			out = append(out, pt)
		}
		if rows.Err() != nil {
			return "", nil, errors.New("PostGIS cannot transform projection controls")
		}
		return version, out, nil
	})
}
