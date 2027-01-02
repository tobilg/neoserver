package datasource

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/airbusgeo/godal"
	"github.com/tobilg/neoserver/internal/crs"
	"github.com/tobilg/neoserver/internal/projection"
)

// VerifyProjection is deliberately opt-in. Passing a syntax check, or
// installing a grid on the server, cannot qualify a database operation.
func VerifyProjection(ctx context.Context, backend Backend, p projection.Probe) (string, error) {
	v, ok := backend.(projection.Verifier)
	if !ok {
		return "", errors.New("source does not support projection verification")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return v.VerifyProjection(ctx, p)
}

// ProjectionReason exposes only local validation messages. Driver errors
// and third-party verifier errors may contain SQL, credentials or paths.
func ProjectionReason(err error) string {
	var issue *projectionError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "Projection check cancelled."
	case errors.Is(err, context.DeadlineExceeded):
		return "Projection check timed out."
	case errors.As(err, &issue):
		return issue.Error()
	default:
		return "The source could not verify this projection."
	}
}

type projectionError struct{ reason string }

func (e *projectionError) Error() string { return e.reason }

func controlIssue(err error) error { return &projectionError{reason: err.Error()} }

// ControlExecutor runs one bounded set in the same engine as the real
// operation. Results must preserve point order and traditional XY.
type ControlExecutor func(context.Context, int, int, [][2]float64) (string, [][2]float64, error)

// CheckProjection compares the executor to a non-ballpark GDAL reference
// in both directions. The threshold is for agreement between engines,
// not a statement of the underlying datum's surveying accuracy.
func CheckProjection(ctx context.Context, p projection.Probe, execute ControlExecutor) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	src, err := crs.Resolve(crs.ToEPSG(p.Source))
	if err != nil {
		return "", controlIssue(err)
	}
	dst, err := crs.Resolve(crs.ToEPSG(p.Target))
	if err != nil {
		return "", controlIssue(err)
	}
	controls, err := projectionControls(p.Bounds, src, dst)
	if err != nil {
		return "", controlIssue(err)
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "xy-v1:0.05m|%d|%s|%v|%v|%v|%v", godal.Version(), crs.PROJVersion(), p, src, dst, controls)
	for direction := range 2 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		expected, err := crs.ControlPoints(src.SRID, dst.SRID, controls, true)
		if err != nil {
			return "", controlIssue(err)
		}
		version, actual, err := execute(ctx, src.SRID, dst.SRID, controls)
		if err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if len(actual) != len(expected) {
			return "", errors.New("incomplete projection control results")
		}
		for i, v := range actual {
			metres := math.Hypot(v[0]-expected[i][0], v[1]-expected[i][1]) * dst.MetresPerUnit
			if !(metres <= 0.05) {
				return "", controlIssue(fmt.Errorf("%s to %s differs from non-ballpark controls by %.4g metres, check datum grid availability", src.Code, dst.Code, metres))
			}
		}
		fmt.Fprintf(hash, "|%s|%v|%v", version, expected, actual)
		if src.SRID == dst.SRID {
			break
		}
		if direction == 0 {
			src, dst = dst, src
			controls = expected
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func projectionControls(bounds [4]float64, src, dst projection.Descriptor) ([][2]float64, error) {
	unknown := bounds == [4]float64{} && src.SRID != dst.SRID
	if unknown {
		// Without layer bounds use interior points of the common area of use.
		// Never infer that arbitrary source coordinates lie in this area.
		a, b := src.Bounds, dst.Bounds
		bounds = [4]float64{max(a[0], b[0]), max(a[1], b[1]), min(a[2], b[2]), min(a[3], b[3])}
		if bounds[0] >= bounds[2] || bounds[1] >= bounds[3] {
			return nil, errors.New("no common area of use for projection controls")
		}
		for i := range 2 {
			inset := (bounds[i+2] - bounds[i]) / 4
			bounds[i] += inset
			bounds[i+2] -= inset
		}
	} else if _, err := crs.TransformBounds(bounds, src.SRID, src.SRID); err != nil {
		return nil, err
	}
	x, y := (bounds[0]+bounds[2])/2, (bounds[1]+bounds[3])/2
	points := make([][2]float64, 0, 9)
	for _, px := range []float64{bounds[0], x, bounds[2]} {
		for _, py := range []float64{bounds[1], y, bounds[3]} {
			points = append(points, [2]float64{px, py})
		}
	}
	if src.SRID == dst.SRID {
		return points, nil
	}
	if unknown {
		return crs.ControlPoints(4326, src.SRID, points, true)
	}
	ll, err := crs.ControlPoints(src.SRID, 4326, points, true)
	if err != nil {
		return nil, err
	}
	for _, d := range []projection.Descriptor{src, dst} {
		b := d.Bounds
		for _, p := range ll {
			inside := p[0] >= b[0] && p[0] <= b[2]
			if b[0] > b[2] {
				inside = p[0] >= b[0] || p[0] <= b[2]
			}
			if !inside || p[1] < b[1] || p[1] > b[3] {
				return nil, fmt.Errorf("source extent outside %s area of use", d.Code)
			}
		}
	}
	return points, nil
}

func VerifyRasterProjection(ctx context.Context, p projection.Probe) (string, error) {
	if p.Write {
		return "", errors.New("raster backend cannot accept vector writes")
	}
	return CheckProjection(ctx, p, func(_ context.Context, src, dst int, points [][2]float64) (string, [][2]float64, error) {
		out, err := crs.ControlPoints(src, dst, points, false)
		return "GDAL", out, err
	})
}

// VerifyDuckDBProjection also accepts the private staging database used
// by imports, before a layer can be opened as an ordinary DataSource.
func VerifyDuckDBProjection(ctx context.Context, db *sql.DB, p projection.Probe) (string, error) {
	if p.Write || p.Coverage {
		return "", errors.New("DuckDB only supports vector reads")
	}
	return CheckProjection(ctx, p, func(ctx context.Context, src, dst int, points [][2]float64) (string, [][2]float64, error) {
		var q strings.Builder
		fmt.Fprintf(&q, `SELECT version(), DuckDB_Proj_Version(), ST_X(pt), ST_Y(pt)
 FROM (SELECT i,ST_Transform(ST_Point(x,y),'EPSG:%d','EPSG:%d',always_xy := true) pt FROM (VALUES `, src, dst)
		args := make([]any, 0, len(points)*2)
		for i, p := range points {
			if i > 0 {
				q.WriteByte(',')
			}
			fmt.Fprintf(&q, "(%d,?::DOUBLE,?::DOUBLE)", i)
			args = append(args, p[0], p[1])
		}
		q.WriteString(") AS inputs(i,x,y)) AS controls ORDER BY i")
		rows, err := db.QueryContext(ctx, q.String(), args...)
		if err != nil {
			return "", nil, errors.New("DuckDB spatial cannot transform projection controls")
		}
		defer rows.Close()
		var version, proj string
		var out [][2]float64
		for rows.Next() {
			var pt [2]float64
			if err := rows.Scan(&version, &proj, &pt[0], &pt[1]); err != nil {
				return "", nil, errors.New("invalid DuckDB projection control result")
			}
			out = append(out, pt)
		}
		if rows.Err() != nil {
			return "", nil, errors.New("DuckDB spatial cannot transform projection controls")
		}
		return "DuckDB " + version + " PROJ " + proj, out, nil
	})
}
