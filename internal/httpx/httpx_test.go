package httpx_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shetabit/gopay/internal/httpx"
)

func TestJSONSendsAndReadsJSON(t *testing.T) {
	var gotMethod, gotContentType, gotAccept, gotAuth, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotMethod, gotBody = r.Method, string(body)
		gotContentType, gotAccept = r.Header.Get("Content-Type"), r.Header.Get("Accept")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":100,"ref_id":12345678901234567890}`)
	}))
	defer server.Close()

	header := http.Header{"Authorization": {"Bearer T"}}
	resp, err := httpx.Client{}.JSON(context.Background(), http.MethodPost, server.URL, header,
		map[string]any{"url": "https://shop.test/back?a=1&b=<2>"})
	if err != nil {
		t.Fatal(err)
	}

	if gotMethod != http.MethodPost || gotContentType != "application/json" || gotAccept != "application/json" {
		t.Errorf("request: %s, Content-Type %q, Accept %q", gotMethod, gotContentType, gotAccept)
	}
	if gotAuth != "Bearer T" {
		t.Errorf("Authorization = %q, want the header given", gotAuth)
	}
	if want := `{"url":"https://shop.test/back?a=1&b=<2>"}`; gotBody != want {
		t.Errorf("body = %s, want %s", gotBody, want)
	}
	if !resp.OK() || resp.Status != http.StatusOK {
		t.Errorf("status = %d, OK() = %v", resp.Status, resp.OK())
	}
	var answer struct {
		Code  int    `json:"code"`
		RefID any    `json:"ref_id"`
		Other string `json:"other"`
	}
	if err := resp.Decode(&answer); err != nil {
		t.Fatal(err)
	}
	if answer.Code != 100 || answer.RefID.(interface{ String() string }).String() != "12345678901234567890" {
		t.Errorf("answer = %+v, want the numbers in full", answer)
	}
}

func TestJSONWithoutABody(t *testing.T) {
	var gotContentType string
	var gotLength int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentType, gotLength = r.Header.Get("Content-Type"), r.ContentLength
	}))
	defer server.Close()

	if _, err := (httpx.Client{}).JSON(context.Background(), http.MethodGet, server.URL, nil, nil); err != nil {
		t.Fatal(err)
	}
	if gotContentType != "" || gotLength != 0 {
		t.Errorf("a request without a body has Content-Type %q and length %d", gotContentType, gotLength)
	}
}

func TestFormSendsAForm(t *testing.T) {
	var gotContentType, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotContentType, gotBody = r.Header.Get("Content-Type"), string(body)
	}))
	defer server.Close()

	_, err := httpx.Client{}.Form(context.Background(), http.MethodPost, server.URL, nil,
		url.Values{"token": {"T 1"}, "amount": {"1000"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotContentType != "application/x-www-form-urlencoded" || gotBody != "amount=1000&token=T+1" {
		t.Errorf("Content-Type %q, body %q", gotContentType, gotBody)
	}
}

func TestDecodeExplainsAnswersThatAreNotJSON(t *testing.T) {
	resp := &httpx.Response{Status: http.StatusBadGateway, Body: []byte("<html>Bad gateway</html>")}

	err := resp.Decode(&struct{}{})

	if err == nil || !strings.Contains(err.Error(), "HTTP 502") || !strings.Contains(err.Error(), "Bad gateway") {
		t.Errorf("Decode error = %v, want the status and the start of the body", err)
	}
}

func TestTheClientOfTheConfigSendsTheRequests(t *testing.T) {
	sent := errors.New("sent by the configured client")
	client := httpx.Client{HTTP: &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
		return nil, sent
	})}}

	_, err := client.JSON(context.Background(), http.MethodPost, "https://gateway.test", nil, nil)

	if !errors.Is(err, sent) {
		t.Errorf("error = %v, want the configured client's", err)
	}
}

func TestRequestsStopWithTheirContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := httpx.Client{}.JSON(ctx, http.MethodPost, "https://gateway.test", nil, nil)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResponseText(t *testing.T) {
	long := strings.Repeat("خطا ", 100)
	tests := map[string]string{
		"  the terminal is not valid\n": "the terminal is not valid",
		long:                            strings.ToValidUTF8(long[:200], "") + "…",
	}
	for body, want := range tests {
		r := &httpx.Response{Body: []byte(body)}
		if got := r.Text(); got != want {
			t.Errorf("Text = %q, want %q", got, want)
		}
	}
}
