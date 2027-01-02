package datasource

import (
	"fmt"
	"strings"

	"github.com/tobilg/neoserver/internal/filter"
	"github.com/tobilg/neoserver/internal/sqlutil"
)

// Clause builders shared by the PostGIS and DuckDB-family feature queries.
// Values are always bound; only quoted identifiers and SRID integers are
// interpolated.

// WhereClause joins predicates with AND, or returns "" when there are none.
func WhereClause(predicates []string) string {
	if len(predicates) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(predicates, " AND ")
}

// OrderByClause orders by the requested sort fields on alias, skipping fields
// that sortable rejects (nil accepts every field). Without requested fields it
// orders by idColumn, when there is one, so paging is stable.
func OrderByClause(alias string, sortBy []SortField, sortable func(string) bool, idColumn string) string {
	if len(sortBy) == 0 {
		if idColumn == "" {
			return ""
		}
		return fmt.Sprintf("ORDER BY %s.%s", alias, sqlutil.QuoteIdent(idColumn))
	}
	var items []string
	for _, field := range sortBy {
		if field.Name == "" || (sortable != nil && !sortable(field.Name)) {
			continue
		}
		direction := "ASC"
		if field.Desc {
			direction = "DESC"
		}
		items = append(items, fmt.Sprintf("%s.%s %s", alias, sqlutil.QuoteIdent(field.Name), direction))
	}
	if len(items) == 0 {
		return ""
	}
	return "ORDER BY " + strings.Join(items, ", ")
}

// LayerSortable accepts the layer's published columns and its ID column.
func LayerSortable(info *LayerInfo) func(string) bool {
	return func(name string) bool {
		_, ok := info.PGTypes[name]
		return ok || name == info.IDColumn
	}
}

// LimitOffsetClause binds limit and offset at argPos and argPos+1.
func LimitOffsetClause(args *[]any, argPos, limit, offset int) string {
	*args = append(*args, limit, offset)
	return fmt.Sprintf("LIMIT $%d OFFSET $%d", argPos, argPos+1)
}

// DuckDBBBoxPredicate binds all envelope coordinates. A zero BBoxSRID
// retains the existing CRS84 convention.
func DuckDBBBoxPredicate(geomExpr string, sourceSRID, bboxSRID, argPos int, bbox *BBox) (string, []any, int, error) {
	return BBoxPredicate(SQLDuckDB, geomExpr, sourceSRID, bboxSRID, argPos, bbox)
}

// BBoxPredicate keeps the indexed native geometry on the left of
// ST_Intersects. Its index envelope and exact refinement both use the same
// transformed polygon. Transforming the stored vertices instead would lose
// intersections along the interior of a curved projected segment.
func BBoxPredicate(dialect SQLDialect, geom string, source, bboxSRID, pos int, bbox *BBox) (string, []any, int, error) {
	if bboxSRID == 0 {
		bboxSRID = 4326
	}
	var args []any
	var clauses []string
	bind := func(b [4]float64, srid int) string {
		suffix := ""
		if dialect == SQLPostGIS {
			suffix = fmt.Sprintf(",%d", srid)
		}
		envelope := fmt.Sprintf("ST_MakeEnvelope($%d, $%d, $%d, $%d%s)", pos, pos+1, pos+2, pos+3, suffix)
		args = append(args, b[0], b[1], b[2], b[3])
		pos += 4
		return envelope
	}
	transform := func(expr string, from, to int) string {
		if dialect == SQLPostGIS {
			return fmt.Sprintf("ST_Transform(%s, %d)", expr, to)
		}
		return fmt.Sprintf("ST_Transform(%s, 'EPSG:%d', 'EPSG:%d', always_xy := true)", expr, from, to)
	}
	for _, part := range bbox.Parts(bboxSRID) {
		b := [4]float64{part.MinX, part.MinY, part.MaxX, part.MaxY}

		var envelope string
		switch {
		case source == 0 || source == bboxSRID:
			envelope = bind(b, bboxSRID)
		case source == 3857 && bboxSRID == 4326, source == 4326 && bboxSRID == 3857:
			envelope = transform(bind(b, bboxSRID), bboxSRID, source)
		default:
			literal := fmt.Sprintf("POLYGON((%[1]g %[2]g,%[3]g %[2]g,%[3]g %[4]g,%[1]g %[4]g,%[1]g %[2]g))", b[0], b[1], b[2], b[3])
			dense, err := filter.DensifyWKT(literal, bboxSRID, source)
			if err != nil {
				return "", nil, pos, err
			}
			expr := fmt.Sprintf("ST_GeomFromText(CAST($%d AS VARCHAR))", pos)
			if dialect == SQLPostGIS {
				expr = fmt.Sprintf("ST_GeomFromText($%d,%d)", pos, bboxSRID)
			}
			args = append(args, dense)
			pos++
			envelope = transform(expr, bboxSRID, source)
		}
		clauses = append(clauses, fmt.Sprintf("ST_Intersects(%s, %s)", geom, envelope))
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args, pos, nil
}
