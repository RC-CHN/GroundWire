package web

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// ResourceStatus exposes an HTTP status without retaining a request URL.
type ResourceStatus int

func (s ResourceStatus) Error() string { return "http_" + strconv.Itoa(int(s)) }

// FailureCode is a low-cardinality diagnostic safe for logs and API clients.
func FailureCode(err error) string {
	var status ResourceStatus
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrBlocked):
		return "blocked"
	case errors.Is(err, ErrRules):
		return "robots_unavailable"
	case errors.Is(err, ErrRobots):
		return "robots"
	default:
		return "failed"
	}
}

// Resource is used for operator-configured feeds. It shares the normal
// document transport, robots policy, slot budget and URL checks. Redirects
// cannot leave the configured origin. Validators never pass between origins.
type Resource struct {
	URL, ETag, LastModified string
	NotModified             bool
	Body                    []byte
}

func (f *Fetcher) Resource(ctx context.Context, raw, etag, last string) (Resource, error) {
	var res Resource
	u, e := URL(raw)
	if e != nil {
		return res, e
	}
	select {
	case f.slots <- struct{}{}:
		defer func() { <-f.slots }()
	case <-ctx.Done():
		return res, ctx.Err()
	}
	if e = f.allowed(ctx, u); e != nil {
		return res, e
	}
	req, e := f.request(ctx, u.String())
	if e != nil {
		return res, e
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if last != "" {
		req.Header.Set("If-Modified-Since", last)
	}
	client := *f.client
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		dest, e := URL(r.URL.String())
		if e != nil || len(via) > 4 || u.Host != dest.Host || u.Scheme != dest.Scheme {
			return ErrURL
		}
		return f.allowed(ctx, dest)
	}
	resp, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		for _, cause := range []error{ErrRobots, ErrRules, ErrURL} {
			if errors.Is(e, cause) {
				return res, cause
			}
		}
		return res, errors.New("feed request failed")
	}
	defer resp.Body.Close()
	res.URL = resp.Request.URL.String()
	if resp.StatusCode == 304 && (etag != "" || last != "") {
		res.NotModified = true
		return res, nil
	}
	if resp.StatusCode != 200 {
		return res, ResourceStatus(resp.StatusCode)
	}
	res.ETag = Clip(resp.Header.Get("ETag"), 512)
	res.LastModified = Clip(resp.Header.Get("Last-Modified"), 128)
	var reader io.Reader = resp.Body
	if strings.HasSuffix(resp.Request.URL.Path, ".gz") && !resp.Uncompressed {
		z, e := gzip.NewReader(io.LimitReader(resp.Body, 4<<20))
		if e != nil {
			return res, ErrContent
		}
		defer z.Close()
		reader = z
	}
	b, e := Read(reader, 4<<20)
	if e != nil {
		return res, e
	}
	res.Body, e = Decode(b, resp.Header.Get("Content-Type"))
	return res, e
}
