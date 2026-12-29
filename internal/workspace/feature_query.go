package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tobilg/neoserver/internal/datasource"
)

// StreamFeatures scans the published query, including SQL views, in one source
// snapshot. It never substitutes the physical table for a SQL-view publication.
func (l *Layer) StreamFeatures(ctx context.Context, ds datasource.DataSource, params datasource.QueryParams) (datasource.FeatureStream, error) {
	if !l.IsSQLView {
		source, ok := ds.(datasource.StreamingDataSource)
		if !ok {
			return nil, fmt.Errorf("source does not support streaming features")
		}
		return source.QueryStream(ctx, l.SourceLayer, params)
	}
	_, config, err := l.sqlViewSource(ds)
	if err != nil {
		return nil, err
	}
	source, ok := ds.(datasource.SQLViewStreamingDataSource)
	if !ok {
		return nil, fmt.Errorf("source does not support streaming SQL views")
	}
	return source.QuerySQLViewStream(ctx, config, params)
}

var ErrFeaturePageTooLarge = errors.New("feature page exceeds byte limit, request fewer features or properties")

// QueryFeaturePage bounds the raw features retained for encoding. When the
// caller requests a lookahead row, never copy or charge that extra feature.
func (l *Layer) QueryFeaturePage(ctx context.Context, ds datasource.DataSource, params datasource.QueryParams, maxBytes int64, pageSize int) ([]json.RawMessage, bool, error) {
	_, physical := ds.(datasource.StreamingDataSource)
	_, view := ds.(datasource.SQLViewStreamingDataSource)
	var features []json.RawMessage
	var total int64
	if (l.IsSQLView && view) || (!l.IsSQLView && physical) {
		stream, err := l.StreamFeatures(ctx, ds, params)
		if err != nil {
			return nil, false, err
		}
		defer stream.Close()
		for stream.Next() {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if pageSize > 0 && len(features) == pageSize {
				return features, true, nil
			}
			feature := stream.Feature()
			total += int64(len(feature))
			if maxBytes > 0 && total > maxBytes {
				return nil, false, ErrFeaturePageTooLarge
			}
			features = append(features, append(json.RawMessage(nil), feature...))
		}
		return features, false, stream.Err()
	}
	features, err := l.QueryFeatures(ctx, ds, params)
	if err != nil {
		return nil, false, err
	}
	more := pageSize > 0 && len(features) > pageSize
	if more {
		features = features[:pageSize]
	}
	for _, feature := range features {
		total += int64(len(feature))
		if maxBytes > 0 && total > maxBytes {
			return nil, false, ErrFeaturePageTooLarge
		}
	}
	return features, more, ctx.Err()
}

// FeatureInfo and the query methods below resolve a publication, not a
// physical table. A SQL view must never fall back to SourceLayer.
func (l *Layer) FeatureInfo(ctx context.Context, ds datasource.DataSource) (*datasource.LayerInfo, error) {
	if !l.IsSQLView {
		return ds.GetLayerInfo(ctx, l.SourceLayer)
	}
	_, config, err := l.sqlViewSource(ds)
	if err != nil {
		return nil, err
	}
	info := &datasource.LayerInfo{Name: l.PublicID, Title: l.Title, GeometryColumn: config.GeometryColumn, GeometryType: config.GeometryType, SRID: config.SRID, IDColumn: config.IDColumn}
	for _, prop := range config.Properties {
		info.Properties = append(info.Properties, datasource.PropertyInfo{Name: prop.Name, Type: prop.Type, JSONType: datasource.JSONType(prop.Type)})
	}
	return info, nil
}

func (l *Layer) QueryFeatures(ctx context.Context, ds datasource.DataSource, params datasource.QueryParams) ([]json.RawMessage, error) {
	if !l.IsSQLView {
		return ds.Query(ctx, l.SourceLayer, params)
	}
	view, config, err := l.sqlViewSource(ds)
	if err != nil {
		return nil, err
	}
	return view.QuerySQLView(ctx, config, params)
}

func (l *Layer) CountFeatures(ctx context.Context, ds datasource.DataSource, params datasource.QueryParams) (int, error) {
	if !l.IsSQLView {
		return ds.Count(ctx, l.SourceLayer, params)
	}
	view, config, err := l.sqlViewSource(ds)
	if err != nil {
		return 0, err
	}
	return view.CountSQLView(ctx, config, params)
}

func (l *Layer) FeatureByID(ctx context.Context, ds datasource.DataSource, id string, outputSRID int) (json.RawMessage, bool, error) {
	if !l.IsSQLView {
		return ds.QueryByID(ctx, l.SourceLayer, id, outputSRID)
	}
	view, config, err := l.sqlViewSource(ds)
	if err != nil {
		return nil, false, err
	}
	if config.IDColumn == "" {
		return nil, false, fmt.Errorf("SQL view %s requires an id_column for item lookup", l.PublicID)
	}
	features, err := view.QuerySQLView(ctx, config, datasource.QueryParams{Limit: 2, OutputSRID: outputSRID, FeatureIDs: []string{id}})
	if err != nil {
		return nil, false, err
	}
	if len(features) > 1 {
		return nil, false, fmt.Errorf("SQL view %s id_column is not unique", l.PublicID)
	}
	if len(features) == 0 {
		return nil, false, nil
	}
	return features[0], true, nil
}

func (l *Layer) sqlViewSource(ds datasource.DataSource) (datasource.SQLViewDataSource, *datasource.SQLViewConfig, error) {
	view, ok := ds.(datasource.SQLViewDataSource)
	if !ok || l.SQLViewConfig == nil {
		return nil, nil, fmt.Errorf("SQL view %s has no usable SQL-view source/configuration", l.PublicID)
	}
	cfg := l.SQLViewConfig
	config := &datasource.SQLViewConfig{SQL: cfg.SQL, GeometryColumn: cfg.GeometryColumn, GeometryType: cfg.GeometryType, SRID: cfg.SRID, IDColumn: cfg.IDColumn, ReadOnly: true}
	for _, prop := range cfg.Properties {
		if prop != nil {
			config.Properties = append(config.Properties, &datasource.SQLViewProperty{Name: prop.Name, Type: prop.Type})
		}
	}
	return view, config, nil
}
