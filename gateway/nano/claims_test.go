package nano_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/nano"
)

func newClaims(t *testing.T) (*nano.ClaimsDir, string) {
	t.Helper()
	dir := t.TempDir()
	claims, err := nano.NewClaimsDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return claims, dir
}

var (
	hashA = strings.Repeat("A", 64)
	hashB = strings.Repeat("B", 64)
)

func TestAClaimIsMadeOnceForItsOrder(t *testing.T) {
	claims, _ := newClaims(t)
	ctx := context.Background()

	if claimed, err := claims.Claim(ctx, hashA, "invoice-1"); !claimed || err != nil {
		t.Fatalf("the first claim = %v, %v, want true", claimed, err)
	}
	if claimed, err := claims.Claim(ctx, hashA, "invoice-1"); claimed || err != nil {
		t.Errorf("the second claim = %v, %v, want false", claimed, err)
	}
}

func TestAClaimedBlockPaysNoOtherOrder(t *testing.T) {
	claims, _ := newClaims(t)
	ctx := context.Background()
	if _, err := claims.Claim(ctx, hashA, "invoice-1"); err != nil {
		t.Fatal(err)
	}

	_, err := claims.Claim(ctx, hashA, "invoice-2")

	if !errors.Is(err, nano.ErrClaimed) || !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("error = %v, want %v", err, nano.ErrClaimed)
	}
	// The order of the refused claim stays free for its own block.
	if claimed, err := claims.Claim(ctx, hashB, "invoice-2"); !claimed || err != nil {
		t.Errorf("the claim of the order with its own block = %v, %v, want true", claimed, err)
	}
}

func TestAnOrderIsNotPaidByTwoBlocks(t *testing.T) {
	claims, _ := newClaims(t)
	ctx := context.Background()
	if _, err := claims.Claim(ctx, hashA, "invoice-1"); err != nil {
		t.Fatal(err)
	}

	if _, err := claims.Claim(ctx, hashB, "invoice-1"); !errors.Is(err, nano.ErrClaimed) {
		t.Errorf("error = %v, want %v", err, nano.ErrClaimed)
	}
}

func TestAClaimSurvivesARestart(t *testing.T) {
	claims, dir := newClaims(t)
	ctx := context.Background()
	if _, err := claims.Claim(ctx, hashA, "invoice-1"); err != nil {
		t.Fatal(err)
	}

	reopened, err := nano.NewClaimsDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	if claimed, err := reopened.Claim(ctx, hashA, "invoice-1"); claimed || err != nil {
		t.Errorf("the claim after a restart = %v, %v, want false", claimed, err)
	}
	if _, err := reopened.Claim(ctx, hashA, "invoice-2"); !errors.Is(err, nano.ErrClaimed) {
		t.Errorf("error = %v, want %v", err, nano.ErrClaimed)
	}
}

func TestConcurrentClaimsOfAnOrderMakeOne(t *testing.T) {
	claims, _ := newClaims(t)
	var made, refused atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			hash := hashA
			if i%2 == 1 {
				hash = hashB
			}
			switch claimed, err := claims.Claim(context.Background(), hash, "invoice-1"); {
			case claimed:
				made.Add(1)
			case errors.Is(err, nano.ErrClaimed):
				refused.Add(1)
			case err != nil:
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if made.Load() != 1 || refused.Load() != 10 {
		t.Errorf("%d claims made and %d refused, want 1 and the 10 of the other block", made.Load(), refused.Load())
	}
}

func TestAClaimNeedsABlockHashAndAnOrder(t *testing.T) {
	claims, _ := newClaims(t)
	for _, test := range [][2]string{{"../../etc/passwd", "invoice-1"}, {"not-a-hash", "invoice-1"}, {hashA, ""}} {
		if _, err := claims.Claim(context.Background(), test[0], test[1]); err == nil || errors.Is(err, nano.ErrClaimed) {
			t.Errorf("Claim(%q, %q): error = %v, want one of the arguments", test[0], test[1], err)
		}
	}
}

var _ nano.Claims = (*nano.ClaimsDir)(nil)
