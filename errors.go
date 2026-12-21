package gopay

import (
	"errors"
	"strings"
)

// Errors a gateway operation can wrap. Test for them with [errors.Is].
var (
	// ErrAlreadyVerified means the gateway had verified the payment before:
	// the payer paid, and the payment was taken into account already.
	ErrAlreadyVerified = errors.New("gopay: payment already verified")

	// ErrPending means the outcome of the payment is not known yet, for example
	// because the gateway did not answer in time: verify the payment again later.
	// The payer may have paid, so do not treat the payment as failed.
	ErrPending = errors.New("gopay: payment outcome not known yet")

	// ErrNotPaid means the payer did not pay: they canceled the payment, or their
	// bank declined it.
	ErrNotPaid = errors.New("gopay: payment not paid")

	// ErrMismatch means what the gateway or the payer's callback reported does not
	// match the transaction, such as another amount or another transaction id.
	ErrMismatch = errors.New("gopay: payment does not match the transaction")

	// ErrInvalidAmount means an amount the gateway cannot take, such as one in
	// another currency, or one that is not more than zero.
	ErrInvalidAmount = errors.New("gopay: invalid amount")

	// ErrUnsupportedOption means the invoice has an option the gateway does not
	// take, such as an option meant for another gateway.
	ErrUnsupportedOption = errors.New("gopay: unsupported invoice option")

	// ErrMissingData means the transaction, the invoice or the callback lacks
	// something the gateway needs, such as the id of the transaction.
	ErrMissingData = errors.New("gopay: missing payment data")

	// ErrUnknownGateway means a Director has no gateway of the name it was
	// asked for.
	ErrUnknownGateway = errors.New("gopay: unknown gateway")
)

// Op names an operation of a gateway.
type Op string

// The operations of a gateway.
const (
	OpPurchase         Op = "purchase"
	OpVerify           Op = "verify"
	OpInquire          Op = "inquire"
	OpCheckEligibility Op = "check eligibility"
	OpSettle           Op = "settle"
	OpCancel           Op = "cancel"
	OpRefund           Op = "refund"
	OpRefundPartially  Op = "refund partially"
	OpUpdate           Op = "update"
)

// Error is the failure of a gateway operation.
//
// Every error a gateway returns is an *Error: use [errors.As] to read the
// code and the message of the gateway, and [errors.Is] to test for one of
// the errors of this package.
type Error struct {
	Gateway string // the name of the gateway, such as "zarinpal"
	Op      Op     // the operation that failed
	Code    string // the gateway's own code for the failure, if it gave one
	Message string // the gateway's description of the failure, often in Persian
	Err     error  // the cause, such as ErrNotPaid or a network error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Gateway)
	b.WriteString(": ")
	b.WriteString(string(e.Op))
	if e.Message == "" && e.Code == "" && e.Err == nil {
		b.WriteString(" failed")
		return b.String()
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Code != "" {
		if e.Message == "" {
			b.WriteString(":")
		}
		b.WriteString(" (code ")
		b.WriteString(e.Code)
		b.WriteString(")")
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

// Unwrap returns the cause of the failure.
func (e *Error) Unwrap() error {
	return e.Err
}
