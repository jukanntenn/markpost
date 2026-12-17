package jobs

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// recorder answers every request with respond (or 200 OK) and records it as
// "METHOD host/path?query [body]", so a test asserts the exact request a
// monitor would have received.
type recorder struct {
	mu       sync.Mutex
	requests []string
	respond  func(*http.Request) *http.Response
	err      error
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (r *recorder) client() *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		var body []byte
		if req.Body != nil {
			body, _ = io.ReadAll(req.Body)
		}
		r.mu.Lock()
		r.requests = append(r.requests, fmt.Sprintf("%s %s%s?%s [%s]", req.Method, req.URL.Host, req.URL.Path, req.URL.RawQuery, body))
		respond, err := r.respond, r.err
		r.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if respond != nil {
			return respond(req), nil
		}
		return response(http.StatusOK, "OK"), nil
	})}
}

func (r *recorder) calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.requests)
}

// callsTo returns the recorded requests sent to one host.
func (r *recorder) callsTo(host string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(r.requests), func(call string) bool {
		return !strings.Contains(call, " "+host+"/")
	})
}

func response(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{},
	}
}
