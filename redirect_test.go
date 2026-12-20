package gopay_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
)

func TestRedirectSendsGetRequestsOn(t *testing.T) {
	tests := []struct {
		name     string
		redirect gopay.Redirect
		want     string
	}{
		{
			name:     "without fields",
			redirect: gopay.Redirect{Method: http.MethodGet, URL: "https://gateway.test/pay/A1"},
			want:     "https://gateway.test/pay/A1",
		},
		{
			name: "with fields",
			redirect: gopay.Redirect{
				Method: http.MethodGet,
				URL:    "https://gateway.test/pay?lang=fa",
				Fields: map[string]string{"token": "T 1", "lang": "en"},
			},
			want: "https://gateway.test/pay?lang=en&token=T+1",
		},
		{
			name:     "without a method",
			redirect: gopay.Redirect{URL: "https://gateway.test/pay/A1"},
			want:     "https://gateway.test/pay/A1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tt.redirect.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/checkout", nil))

			if w.Code != http.StatusSeeOther {
				t.Errorf("status = %d, want %d", w.Code, http.StatusSeeOther)
			}
			if got := w.Header().Get("Location"); got != tt.want {
				t.Errorf("Location = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRedirectPostsAForm(t *testing.T) {
	redirect := gopay.Redirect{
		Method: http.MethodPost,
		URL:    "https://gateway.test/pay?a=1&b=2",
		Fields: map[string]string{"RefId": "R1", "MobileNo": `"><script>alert(1)</script>`},
	}

	w := httptest.NewRecorder()
	redirect.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/checkout", nil))

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if got := w.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	page := w.Body.String()
	for _, want := range []string{
		`<form method="post" action="https://gateway.test/pay?a=1&amp;b=2">`,
		`<input type="hidden" name="MobileNo" value="&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;">`,
		`<input type="hidden" name="RefId" value="R1">`,
		`<button type="submit">`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s:\n%s", want, page)
		}
	}
	if strings.Index(page, `name="MobileNo"`) > strings.Index(page, `name="RefId"`) {
		t.Errorf("the fields are not in the order of their names:\n%s", page)
	}
}

func TestRedirectWritesGetFormsWithTheQueryOfTheURL(t *testing.T) {
	redirect := gopay.Redirect{
		Method: http.MethodGet,
		URL:    "https://gateway.test/pay?lang=fa",
		Fields: map[string]string{"token": "T1"},
	}

	var page strings.Builder
	if err := redirect.WriteHTML(&page); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`<form method="get" action="https://gateway.test/pay">`,
		`<input type="hidden" name="lang" value="fa">`,
		`<input type="hidden" name="token" value="T1">`,
	} {
		if !strings.Contains(page.String(), want) {
			t.Errorf("the page lacks %s:\n%s", want, page.String())
		}
	}
}

func TestRedirectJSON(t *testing.T) {
	data, err := json.Marshal(gopay.Redirect{
		Method: http.MethodPost,
		URL:    "https://gateway.test/pay",
		Fields: map[string]string{"RefId": "R1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"method":"POST","url":"https://gateway.test/pay","fields":{"RefId":"R1"}}`; got != want {
		t.Errorf("json.Marshal = %s, want %s", got, want)
	}
}
