package oauth_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/oauth"
)

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func counter(lifetime time.Duration) (oauth.Fetch, *atomic.Int32) {
	var fetches atomic.Int32
	return func(context.Context) (string, time.Duration, error) {
		n := fetches.Add(1)
		return "token-" + strconv.Itoa(int(n)), lifetime, nil
	}, &fetches
}

func TestGetKeepsTheTokenUntilItExpires(t *testing.T) {
	c := &clock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	token := &oauth.Token{Now: c.Now}
	fetch, fetches := counter(10 * time.Minute)

	for _, step := range []struct {
		after time.Duration
		want  string
	}{
		{0, "token-1"},
		{9 * time.Minute, "token-1"},
		{40 * time.Second, "token-2"}, // less than 30 seconds of the first one were left
	} {
		c.now = c.now.Add(step.after)
		got, err := token.Get(context.Background(), fetch)
		if err != nil || got != step.want {
			t.Errorf("after %v: Get = %q, %v, want %q", step.after, got, err, step.want)
		}
	}
	if fetches.Load() != 2 {
		t.Errorf("fetched %d tokens, want 2", fetches.Load())
	}
}

func TestGetDoesNotKeepTokensOfUnknownLifetime(t *testing.T) {
	token := &oauth.Token{}
	fetch, fetches := counter(0)

	for range 2 {
		if _, err := token.Get(context.Background(), fetch); err != nil {
			t.Fatal(err)
		}
	}
	if fetches.Load() != 2 {
		t.Errorf("fetched %d tokens, want 2", fetches.Load())
	}
}

func TestGetReturnsTheErrorOfTheFetch(t *testing.T) {
	failure := errors.New("bad credentials")
	token := &oauth.Token{}

	_, err := token.Get(context.Background(), func(context.Context) (string, time.Duration, error) {
		return "", 0, failure
	})

	if !errors.Is(err, failure) {
		t.Errorf("Get error = %v, want the fetch's", err)
	}
}

func TestGetFetchesOnceForConcurrentCalls(t *testing.T) {
	token := &oauth.Token{}
	fetch, fetches := counter(time.Hour)

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := token.Get(context.Background(), fetch); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if fetches.Load() != 1 {
		t.Errorf("fetched %d tokens, want 1", fetches.Load())
	}
}

func TestCallRetriesOnceWithAFreshTokenWhenTheTokenIsRefused(t *testing.T) {
	token := &oauth.Token{}
	fetch, fetches := counter(time.Hour)
	var used []string

	resp, err := token.Call(context.Background(), fetch, func(value string) (*httpx.Response, error) {
		used = append(used, value)
		if value == "token-1" {
			return &httpx.Response{Status: http.StatusUnauthorized}, nil
		}
		return &httpx.Response{Status: http.StatusOK}, nil
	})

	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("Call = %v, %v", resp, err)
	}
	if len(used) != 2 || used[1] != "token-2" || fetches.Load() != 2 {
		t.Errorf("used the tokens %q after %d fetches", used, fetches.Load())
	}
}

func TestCallGivesUpAfterTheSecondRefusal(t *testing.T) {
	token := &oauth.Token{}
	fetch, _ := counter(time.Hour)
	calls := 0

	resp, err := token.Call(context.Background(), fetch, func(string) (*httpx.Response, error) {
		calls++
		return &httpx.Response{Status: http.StatusUnauthorized}, nil
	})

	if err != nil || resp.Status != http.StatusUnauthorized || calls != 2 {
		t.Errorf("Call = %v, %v after %d calls, want the refusal after 2", resp, err, calls)
	}
}
