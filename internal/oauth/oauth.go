// Package oauth keeps the access tokens of the gateways that take them, so
// that one token serves many payments.
package oauth

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/shetabit/gopay/internal/httpx"
)

// Fetch gets a new access token, and tells how long it lasts: zero or less
// if the gateway did not tell.
type Fetch func(ctx context.Context) (token string, lifetime time.Duration, err error)

// Token is an access token, fetched when it is first needed and again once it
// expired. The zero Token is ready to use, and safe for concurrent use.
type Token struct {
	Now func() time.Time // nil means time.Now

	mu      sync.Mutex
	value   string
	expires time.Time
}

// Get returns the token, and fetches one if there is none that lasts. A
// token whose lifetime is not known serves one call only.
func (t *Token) Get(ctx context.Context, fetch Fetch) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.value != "" && t.now().Before(t.expires) {
		return t.value, nil
	}
	value, lifetime, err := fetch(ctx)
	if err != nil {
		return "", err
	}
	t.value, t.expires = value, t.now().Add(lifetime-min(30*time.Second, lifetime/10))
	return value, nil
}

// Forget drops the token if it is still value, such as after the gateway
// refused it.
func (t *Token) Forget(value string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.value == value {
		t.value = ""
	}
}

// Call makes a call with the token. If the gateway refuses the token with
// 401 Unauthorized, it calls once more with a fresh token.
func (t *Token) Call(ctx context.Context, fetch Fetch, call func(token string) (*httpx.Response, error)) (*httpx.Response, error) {
	for try := 1; ; try++ {
		value, err := t.Get(ctx, fetch)
		if err != nil {
			return nil, err
		}
		resp, err := call(value)
		if err != nil || resp.Status != http.StatusUnauthorized || try == 2 {
			return resp, err
		}
		t.Forget(value)
	}
}

func (t *Token) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}
