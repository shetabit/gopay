// Package httpx sends the HTTP requests of the gateways and reads their
// answers.
package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxAnswer is the most bytes of an answer that are read.
const maxAnswer = 4 << 20

// defaultClient gives up on gateways that do not answer in time.
var defaultClient = &http.Client{Timeout: 30 * time.Second}

// Client sends the requests of a gateway.
type Client struct {
	HTTP *http.Client // nil means a client that gives up after 30 seconds
}

// Response is the answer of a gateway.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// OK reports whether the status of the answer is 2xx.
func (r *Response) OK() bool {
	return r.Status >= 200 && r.Status < 300
}

// Decode reads the JSON answer into v, keeping numbers in v's interface
// values as json.Number. It fails, with the status and the start of the
// body, for an answer that is not JSON.
func (r *Response) Decode(v any) error {
	decoder := json.NewDecoder(bytes.NewReader(r.Body))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return r.Unexpected(err)
	}
	return nil
}

// Text returns the start of the body as text, for the gateways that refuse
// in plain text.
func (r *Response) Text() string {
	return strings.TrimSpace(strings.ToValidUTF8(snippet(r.Body), ""))
}

// Unexpected returns err as the error of an answer the gateway was not
// expected to give, with the status and the start of the body.
func (r *Response) Unexpected(err error) error {
	return fmt.Errorf("unexpected answer (HTTP %d): %q: %w", r.Status, snippet(r.Body), err)
}

// Do sends a request with the body and the header given.
func (c Client) Do(ctx context.Context, method, rawURL string, header http.Header, body []byte) (*Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, err
	}
	maps.Copy(req.Header, header)
	client := c.HTTP
	if client == nil {
		client = defaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return nil, err
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: data}, nil
}

// JSON sends a request that accepts JSON, with in as its JSON body unless
// it is nil.
func (c Client) JSON(ctx context.Context, method, rawURL string, header http.Header, in any) (*Response, error) {
	header = with(header, "Accept", "application/json")
	var body []byte
	if in != nil {
		data, err := Marshal(in)
		if err != nil {
			return nil, err
		}
		body = data
		header.Set("Content-Type", "application/json")
	}
	return c.Do(ctx, method, rawURL, header, body)
}

// Form sends a request with the form as its body.
func (c Client) Form(ctx context.Context, method, rawURL string, header http.Header, form url.Values) (*Response, error) {
	header = with(header, "Content-Type", "application/x-www-form-urlencoded")
	return c.Do(ctx, method, rawURL, header, []byte(form.Encode()))
}

// Marshal returns the JSON of v, without escaping HTML characters, for the
// gateways that sign the bodies they are sent.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// with returns a copy of the header with the value set.
func with(header http.Header, name, value string) http.Header {
	header = header.Clone()
	if header == nil {
		header = http.Header{}
	}
	header.Set(name, value)
	return header
}

// snippet returns the start of a body, to explain an answer.
func snippet(body []byte) string {
	const most = 200
	if len(body) > most {
		return string(body[:most]) + "…"
	}
	return string(body)
}
