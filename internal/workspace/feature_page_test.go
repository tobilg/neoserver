package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tobilg/neoserver/internal/datasource"
)

type pageSource struct {
	datasource.DataSource
	datasource.StreamingDataSource
	stream *pageStream
}

func (s pageSource) QueryStream(context.Context, string, datasource.QueryParams) (datasource.FeatureStream, error) {
	return s.stream, nil
}

type pageStream struct {
	rows   []json.RawMessage
	index  int
	closed bool
}

func (s *pageStream) Next() bool               { s.index++; return s.index <= len(s.rows) }
func (s *pageStream) Feature() json.RawMessage { return s.rows[s.index-1] }
func (s *pageStream) Close() error             { s.closed = true; return nil }
func (s *pageStream) Err() error               { return nil }

func TestFeaturePageStopsAtByteLimitOrLookahead(t *testing.T) {
	for _, lookahead := range []bool{false, true} {
		stream := &pageStream{rows: []json.RawMessage{json.RawMessage(`{}`), json.RawMessage(`{"geometry":null}`), json.RawMessage(`{}`)}}
		size := 0
		if lookahead {
			size = 1
		}
		page, more, err := (&Layer{}).QueryFeaturePage(t.Context(), pageSource{stream: stream}, datasource.QueryParams{Limit: 3}, 2, size)
		if !stream.closed || stream.index != 2 {
			t.Fatalf("stream state %+v", stream)
		}
		if lookahead {
			if err != nil || len(page) != 1 || !more {
				t.Fatalf("lookahead %v %v %v", page, more, err)
			}
		} else if !errors.Is(err, ErrFeaturePageTooLarge) || len(page) != 0 {
			t.Fatalf("overflow returned %v %v", page, err)
		}
	}
}
