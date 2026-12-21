package gopay_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/shetabit/gopay"
)

func TestErrorMessage(t *testing.T) {
	tests := []struct {
		name string
		err  *gopay.Error
		want string
	}{
		{
			name: "gateway message and code",
			err:  &gopay.Error{Gateway: "zarinpal", Op: gopay.OpVerify, Code: "-54", Message: "اتوریتی نامعتبر است"},
			want: "zarinpal: verify: اتوریتی نامعتبر است (code -54)",
		},
		{
			name: "cause only",
			err:  &gopay.Error{Gateway: "sep", Op: gopay.OpPurchase, Err: errors.New("connection refused")},
			want: "sep: purchase: connection refused",
		},
		{
			name: "message and cause",
			err: &gopay.Error{
				Gateway: "zarinpal", Op: gopay.OpVerify, Code: "101", Message: "قبلا وریفای شده",
				Err: gopay.ErrAlreadyVerified,
			},
			want: "zarinpal: verify: قبلا وریفای شده (code 101): gopay: payment already verified",
		},
		{
			name: "nothing but the operation",
			err:  &gopay.Error{Gateway: "local", Op: gopay.OpRefund},
			want: "local: refund failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestErrorUnwrapsItsCause(t *testing.T) {
	err := fmt.Errorf("verify order 42: %w", &gopay.Error{
		Gateway: "zarinpal", Op: gopay.OpVerify, Err: gopay.ErrAlreadyVerified,
	})

	if !errors.Is(err, gopay.ErrAlreadyVerified) {
		t.Errorf("errors.Is(%v, ErrAlreadyVerified) = false", err)
	}
	var gatewayErr *gopay.Error
	if !errors.As(err, &gatewayErr) || gatewayErr.Gateway != "zarinpal" {
		t.Errorf("errors.As(%v) did not find the gateway error", err)
	}
}
