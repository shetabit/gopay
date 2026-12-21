package gatewaytest_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func TestServerAnswersAndRecords(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.JSON("POST /pay", http.StatusCreated, `{"token":"T1"}`)
	server.Text("GET /status", http.StatusOK, "text/xml", "<ok/>")

	resp := post(t, server.URL+"/pay?lang=fa", "application/json", `{"amount":1000}`)
	if resp.StatusCode != http.StatusCreated || read(t, resp) != `{"token":"T1"}` {
		t.Errorf("POST /pay answered %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	resp = get(t, server.URL+"/status")
	if resp.StatusCode != http.StatusOK || read(t, resp) != "<ok/>" || resp.Header.Get("Content-Type") != "text/xml" {
		t.Errorf("GET /status answered %d", resp.StatusCode)
	}

	if got := len(server.Requests()); got != 2 {
		t.Fatalf("recorded %d requests, want 2", got)
	}
	first := server.Request(0)
	if first.Method != http.MethodPost || first.Path != "/pay" || first.Query().Get("lang") != "fa" {
		t.Errorf("first request = %s %s?%s", first.Method, first.Path, first.RawQuery)
	}
	if got := first.JSON(t)["amount"]; got != float64(1000) {
		t.Errorf("JSON amount = %v", got)
	}
	if got := first.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("recorded Content-Type = %q", got)
	}
}

func TestServerAnswersInTurn(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Sequence("POST /token",
		gatewaytest.Answer{Status: http.StatusUnauthorized, Body: "no"},
		gatewaytest.Answer{Status: http.StatusOK, Body: "yes"},
	)

	for _, want := range []string{"no", "yes", "yes"} {
		if got := read(t, post(t, server.URL+"/token", "text/plain", "")); got != want {
			t.Errorf("answer = %q, want %q", got, want)
		}
	}
}

func TestServerReadsForms(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.JSON("POST /verify", http.StatusOK, `{}`)

	post(t, server.URL+"/verify", "application/x-www-form-urlencoded", url.Values{"RefNum": {"R1"}}.Encode())

	if got := server.Request(0).Form(t).Get("RefNum"); got != "R1" {
		t.Errorf("form RefNum = %q", got)
	}
}

type errorRecorder struct {
	testing.TB
	errors []string
}

func (r *errorRecorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestServerFailsTestsOnUnexpectedRequests(t *testing.T) {
	recorder := &errorRecorder{TB: t}
	server := gatewaytest.NewServer(recorder)

	resp := get(t, server.URL+"/nowhere")

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("an unexpected request answered %d, want 404", resp.StatusCode)
	}
	if len(recorder.errors) != 1 || !strings.Contains(recorder.errors[0], "GET /nowhere") {
		t.Errorf("the test got the errors %q, want one about GET /nowhere", recorder.errors)
	}
}

func post(t *testing.T, rawURL, contentType, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, rawURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func get(t *testing.T, rawURL string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func read(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestClientSendsTheRequestsOfAnyHostToTheServer(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.JSON("POST api.gateway.test/pay", http.StatusOK, `{"host":"api"}`)
	server.JSON("POST /pay", http.StatusOK, `{"host":"any"}`)

	for _, test := range []struct{ host, want string }{{"api.gateway.test", `{"host":"api"}`}, {"other.test", `{"host":"any"}`}} {
		host, want := test.host, test.want
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			"https://"+host+"/pay?x=1", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := read(t, resp); got != want {
			t.Errorf("%s answered %s, want %s", host, got, want)
		}
	}

	if got := server.Request(0).URL; got != "https://api.gateway.test/pay?x=1" {
		t.Errorf("recorded URL = %q, want the one requested", got)
	}
	if server.Request(0).Header.Get("X-Gatewaytest-Url") != "" {
		t.Error("the recorded header has the URL of the client")
	}
}

func TestErrorReturnsTheErrorOfTheGateway(t *testing.T) {
	want := &gopay.Error{Gateway: "zarinpal", Op: gopay.OpVerify, Code: "-54"}

	if got := gatewaytest.Error(t, fmt.Errorf("wrapped: %w", want), "zarinpal", gopay.OpVerify); got != want {
		t.Errorf("Error = %v, want %v", got, want)
	}
}
