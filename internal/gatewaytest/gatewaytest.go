// Package gatewaytest has a fake gateway for the tests of the gateways: a
// server that answers their requests and records them.
package gatewaytest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// Server is a fake gateway. It fails the test on a request it has no answer
// for.
type Server struct {
	URL string // the base URL of the server, without a trailing slash

	t   testing.TB
	mux *http.ServeMux

	mu       sync.Mutex
	requests []*Request
}

// NewServer starts a fake gateway, which stops when the test ends.
func NewServer(t testing.TB) *Server {
	s := &Server{t: t, mux: http.NewServeMux()}
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(server.Close)
	s.URL = server.URL
	return s
}

// Handle answers the requests that match pattern with h. The pattern is one
// of http.ServeMux, such as "POST /pay".
func (s *Server) Handle(pattern string, h http.HandlerFunc) {
	s.mux.HandleFunc(pattern, h)
}

// JSON answers the requests that match pattern with a JSON body.
func (s *Server) JSON(pattern string, status int, body string) {
	s.Sequence(pattern, Answer{Status: status, ContentType: "application/json", Body: body})
}

// Text answers the requests that match pattern with a body of the content
// type given.
func (s *Server) Text(pattern string, status int, contentType, body string) {
	s.Sequence(pattern, Answer{Status: status, ContentType: contentType, Body: body})
}

// Answer is an answer of the server.
type Answer struct {
	Status      int
	ContentType string // empty means application/json
	Body        string
}

// Sequence answers the requests that match pattern with the answers in
// turn, and with the last one once there are no more.
func (s *Server) Sequence(pattern string, answers ...Answer) {
	var mu sync.Mutex
	next := 0
	s.Handle(pattern, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		answer := answers[min(next, len(answers)-1)]
		next++
		mu.Unlock()
		contentType := answer.ContentType
		if contentType == "" {
			contentType = "application/json"
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(answer.Status)
		_, _ = io.WriteString(w, answer.Body)
	})
}

// Requests returns the requests the server got, in order.
func (s *Server) Requests() []*Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Request(nil), s.requests...)
}

// Request returns the request the server got at index i, and fails the test
// now if it got fewer.
func (s *Server) Request(i int) *Request {
	s.t.Helper()
	requests := s.Requests()
	if i >= len(requests) {
		s.t.Fatalf("gatewaytest: the server got %d requests, not one at index %d", len(requests), i)
	}
	return requests[i]
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.mu.Lock()
	s.requests = append(s.requests, &Request{
		Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery, Header: r.Header.Clone(), Body: body,
	})
	s.mu.Unlock()
	if _, pattern := s.mux.Handler(r); pattern == "" {
		s.t.Errorf("gatewaytest: unexpected request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// Request is a request the server got.
type Request struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

// Query returns the parameters of the query of the request.
func (r *Request) Query() url.Values {
	query, _ := url.ParseQuery(r.RawQuery)
	return query
}

// JSON returns the JSON object of the body, and fails the test if there is
// none.
func (r *Request) JSON(t testing.TB) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(r.Body, &object); err != nil {
		t.Fatalf("gatewaytest: the body of %s %s is not a JSON object: %v\n%s", r.Method, r.Path, err, r.Body)
	}
	return object
}

// Form returns the form of the body, and fails the test if there is none.
func (r *Request) Form(t testing.TB) url.Values {
	t.Helper()
	form, err := url.ParseQuery(string(r.Body))
	if err != nil {
		t.Fatalf("gatewaytest: the body of %s %s is not a form: %v", r.Method, r.Path, err)
	}
	return form
}
