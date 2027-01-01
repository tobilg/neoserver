package tilearchive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/tobilg/neoserver/internal/datasource/pathpolicy"
)

// A reader is pinned to one generation by an open file descriptor or a strong
// validator. Never retry a failed precondition against a different generation.
type object struct {
	size   uint64
	local  *os.File
	client *http.Client
	get    func(context.Context, string, string) (*http.Response, error)
	etag   string
	stale  atomic.Bool
}

func (f *Factory) object(ctx context.Context, u *url.URL, lease *pathpolicy.Lease) (*object, error) {
	o := &object{}
	if lease != nil {
		file, err := os.Open(lease.Path)
		if err != nil {
			return nil, ErrUnavailable
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return nil, ErrUnavailable
		}
		o.local = file
		o.size = uint64(info.Size())
		return o, nil
	}
	if err := pathpolicy.CheckRangeURL(u); err != nil {
		return nil, err
	}
	if u.Scheme == "https" {
		o.client = f.rangeClient()
		o.get = func(ctx context.Context, rng, etag string) (*http.Response, error) {
			req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Range", rng)
			req.Header.Set("Accept-Encoding", "identity")
			if etag != "" {
				req.Header.Set("If-Match", etag)
			}
			return o.client.Do(req)
		}
	} else {
		cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(f.config.S3Region), config.WithRetryMaxAttempts(2))
		if err != nil {
			return nil, ErrUnavailable
		}
		client := s3.NewFromConfig(cfg, func(opt *s3.Options) {
			opt.UsePathStyle = f.config.S3UsePathStyle
			if f.config.S3Endpoint != "" {
				opt.BaseEndpoint = aws.String(f.config.S3Endpoint)
			}
		})
		o.get = func(ctx context.Context, rng, etag string) (*http.Response, error) {
			input := &s3.GetObjectInput{Bucket: aws.String(u.Host), Key: aws.String(strings.TrimPrefix(u.Path, "/")), Range: aws.String(rng)}
			if etag != "" {
				input.IfMatch = aws.String(etag)
			}
			out, err := client.GetObject(ctx, input)
			if err != nil {
				var response *smithyhttp.ResponseError
				if errors.As(err, &response) && response.HTTPStatusCode() == http.StatusPreconditionFailed {
					o.stale.Store(true)
				}
				return nil, ErrUnavailable
			}
			raw, ok := middleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response)
			if !ok {
				out.Body.Close()
				return nil, ErrUnavailable
			}
			resp := &http.Response{StatusCode: raw.StatusCode, Header: raw.Header, Body: out.Body}
			return resp, nil
		}
	}
	// Probe a single byte before trusting the size in any archive field.
	if _, err := o.remote(ctx, section{0, 1}); err != nil {
		o.close()
		return nil, err
	}
	return o, nil
}

func (o *object) close() error {
	if o.client != nil {
		o.client.CloseIdleConnections()
	}
	if o.local != nil {
		return o.local.Close()
	}
	return nil
}

func (o *object) read(ctx context.Context, s section, limit int, compressed bool) ([]byte, error) {
	if !s.within(o.size) {
		return nil, ErrInvalid
	}
	if s.size > uint64(limit) {
		return nil, ErrLimit
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var b []byte
	var err error
	if o.local != nil {
		b = make([]byte, int(s.size))
		if _, err = o.local.ReadAt(b, int64(s.offset)); err != nil {
			return nil, ErrUnavailable
		}
	} else {
		b, err = o.remote(ctx, s)
		if err != nil {
			return nil, err
		}
	}
	if compressed {
		return inflate(b, limit)
	}
	return b, nil
}

func (o *object) remote(ctx context.Context, s section) ([]byte, error) {
	if o.stale.Load() || s.size == 0 {
		return nil, ErrUnavailable
	}
	span := fmt.Sprintf("%d-%d", s.offset, s.offset+s.size-1)
	resp, err := o.get(ctx, "bytes="+span, o.etag)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		o.stale.Store(true)
		return nil, ErrUnavailable
	}
	encoding := resp.Header.Get("Content-Encoding")
	if resp.StatusCode != 206 || (encoding != "" && encoding != "identity") {
		return nil, errors.New("archive origin must honor identity byte ranges")
	}
	tag := resp.Header.Get("ETag")
	prefix, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	size, err := strconv.ParseUint(total, 10, 63)
	if !ok || err != nil || prefix != "bytes "+span || !s.within(size) || len(tag) < 3 || strings.ContainsAny(tag[1:len(tag)-1], "\" \t") || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return nil, errors.New("invalid range or missing strong ETag")
	}
	if o.etag == "" {
		o.etag, o.size = tag, size
	} else if tag != o.etag || size != o.size {
		o.stale.Store(true)
		return nil, ErrUnavailable
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(s.size)+1))
	if err != nil || uint64(len(b)) != s.size {
		return nil, ErrUnavailable
	}
	return b, nil
}
