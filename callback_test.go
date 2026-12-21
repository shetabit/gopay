package gopay_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
)

func TestCallbackParams(t *testing.T) {
	var multipartBody bytes.Buffer
	parts := multipart.NewWriter(&multipartBody)
	if err := parts.WriteField("State", "OK"); err != nil {
		t.Fatal(err)
	}
	if err := parts.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		method      string
		target      string
		contentType string
		body        string
		want        url.Values
	}{
		{
			name:   "query",
			method: http.MethodGet,
			target: "/callback?Authority=A1&Status=OK",
			want:   url.Values{"Authority": {"A1"}, "Status": {"OK"}},
		},
		{
			name:        "form before query",
			method:      http.MethodPost,
			target:      "/callback?order=42&State=NOK",
			contentType: "application/x-www-form-urlencoded",
			body:        "State=OK&RefNum=R1",
			want:        url.Values{"order": {"42"}, "State": {"OK", "NOK"}, "RefNum": {"R1"}},
		},
		{
			name:        "multipart form",
			method:      http.MethodPost,
			target:      "/callback",
			contentType: parts.FormDataContentType(),
			body:        multipartBody.String(),
			want:        url.Values{"State": {"OK"}},
		},
		{
			name:        "json",
			method:      http.MethodPost,
			target:      "/callback?order=42",
			contentType: "application/json; charset=utf-8",
			body:        `{"status":"paid","amount":15000.5,"paid":true,"fee":null,"payer":{"id":7}}`,
			want: url.Values{
				"order":  {"42"},
				"status": {"paid"},
				"amount": {"15000.5"},
				"paid":   {"true"},
				"fee":    {""},
				"payer":  {`{"id":7}`},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(tt.method, tt.target, strings.NewReader(tt.body))
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}

			got, err := gopay.CallbackParams(r)

			if err != nil {
				t.Fatalf("CallbackParams: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("CallbackParams = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCallbackParamsRefusesBrokenBodies(t *testing.T) {
	for _, contentType := range []string{"application/json", "multipart/form-data; boundary=x"} {
		r := httptest.NewRequest(http.MethodPost, "/callback", strings.NewReader("{broken"))
		r.Header.Set("Content-Type", contentType)

		if _, err := gopay.CallbackParams(r); err == nil {
			t.Errorf("CallbackParams of a broken %s body: no error", contentType)
		}
	}
}
