package gopay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// Director holds gateways by their names, as the Payment of multipay holds
// its drivers. [Director.Via] chooses one of them by its name, so that the
// gateway of the payments can be switched by a name alone, such as one of
// your config.
//
// A Director is safe for concurrent use by multiple goroutines.
type Director struct {
	gateways map[string]Gateway
}

// NewDirector returns a director of the gateways. It fails if a gateway is
// nil, has no name, or has the name of another.
func NewDirector(gateways ...Gateway) (*Director, error) {
	d := &Director{gateways: make(map[string]Gateway, len(gateways))}
	for i, g := range gateways {
		if g == nil {
			return nil, fmt.Errorf("gopay: gateway %d is nil", i)
		}
		name := g.Name()
		if name == "" {
			return nil, fmt.Errorf("gopay: gateway %d has no name", i)
		}
		if _, ok := d.gateways[name]; ok {
			return nil, fmt.Errorf("gopay: two gateways are named %q", name)
		}
		d.gateways[name] = g
	}
	return d, nil
}

// Via returns the driver of the gateway of the name, such as "zarinpal".
// Make the operations on a payment via tx.Gateway, the gateway that took
// it, so that they still reach it after a switch to another gateway.
//
// If the director has no gateway of the name, every operation of the driver
// fails with ErrUnknownGateway.
func (d *Director) Via(name string) Driver {
	return Driver{name: name, gateway: d.gateways[name]}
}

// Driver is a gateway that a [Director] chose by its name. It has every
// operation, so that the code that uses it stays the same whatever the
// gateway: an operation the gateway does not support fails with
// [errors.ErrUnsupported], and [Driver.Supports] tells which it supports.
//
// An operation on a transaction of another gateway fails with ErrMismatch,
// before it reaches the gateway.
type Driver struct {
	name    string
	gateway Gateway // nil if the director has no gateway of the name
}

// Name returns the name of the gateway.
func (d Driver) Name() string { return d.name }

// Supports tells whether the gateway makes the operation, such as OpRefund.
func (d Driver) Supports(op Op) bool {
	var ok bool
	switch op {
	case OpPurchase, OpVerify:
		ok = d.gateway != nil
	case OpInquire:
		_, ok = d.gateway.(Inquirer)
	case OpCheckEligibility:
		_, ok = d.gateway.(EligibilityChecker)
	case OpSettle:
		_, ok = d.gateway.(Settler)
	case OpCancel:
		_, ok = d.gateway.(Canceler)
	case OpRefund:
		_, ok = d.gateway.(Refunder)
	case OpRefundPartially:
		_, ok = d.gateway.(PartialRefunder)
	case OpUpdate:
		_, ok = d.gateway.(Updater)
	}
	return ok
}

// check returns why the driver cannot make the operation op on tx, if it
// cannot. An operation on an invoice passes the zero Transaction.
func (d Driver) check(op Op, tx Transaction) error {
	var err error
	switch {
	case d.gateway == nil:
		err = ErrUnknownGateway
	case !d.Supports(op):
		err = errors.ErrUnsupported
	case tx.Gateway != "" && tx.Gateway != d.name:
		err = fmt.Errorf("%w: the transaction is of the gateway %q", ErrMismatch, tx.Gateway)
	default:
		return nil
	}
	return &Error{Gateway: d.name, Op: op, Err: err}
}

// Purchase registers a payment of the invoice: see [Gateway].
func (d Driver) Purchase(ctx context.Context, inv Invoice) (*Checkout, error) {
	if err := d.check(OpPurchase, Transaction{}); err != nil {
		return nil, err
	}
	return d.gateway.Purchase(ctx, inv)
}

// Verify confirms that the payer paid the transaction: see [Gateway].
func (d Driver) Verify(ctx context.Context, tx Transaction, params url.Values) (*Receipt, error) {
	if err := d.check(OpVerify, tx); err != nil {
		return nil, err
	}
	return d.gateway.Verify(ctx, tx, params)
}

// Inquire tells the status of the payment: see [Inquirer].
func (d Driver) Inquire(ctx context.Context, tx Transaction) (*Inquiry, error) {
	if err := d.check(OpInquire, tx); err != nil {
		return nil, err
	}
	return d.gateway.(Inquirer).Inquire(ctx, tx)
}

// CheckEligibility tells whether the payer can pay the invoice through the
// gateway: see [EligibilityChecker].
func (d Driver) CheckEligibility(ctx context.Context, inv Invoice) (*Eligibility, error) {
	if err := d.check(OpCheckEligibility, Transaction{}); err != nil {
		return nil, err
	}
	return d.gateway.(EligibilityChecker).CheckEligibility(ctx, inv)
}

// Settle settles the verified payment: see [Settler].
func (d Driver) Settle(ctx context.Context, tx Transaction) (*Receipt, error) {
	if err := d.check(OpSettle, tx); err != nil {
		return nil, err
	}
	return d.gateway.(Settler).Settle(ctx, tx)
}

// Cancel cancels the payment before it is settled: see [Canceler].
func (d Driver) Cancel(ctx context.Context, tx Transaction) (*Receipt, error) {
	if err := d.check(OpCancel, tx); err != nil {
		return nil, err
	}
	return d.gateway.(Canceler).Cancel(ctx, tx)
}

// Refund gives the payer back the whole amount of the payment: see
// [Refunder].
func (d Driver) Refund(ctx context.Context, tx Transaction) (*Receipt, error) {
	if err := d.check(OpRefund, tx); err != nil {
		return nil, err
	}
	return d.gateway.(Refunder).Refund(ctx, tx)
}

// RefundPartially gives the payer back the amount, a part of the payment:
// see [PartialRefunder].
func (d Driver) RefundPartially(ctx context.Context, tx Transaction, amount Money) (*Receipt, error) {
	if err := d.check(OpRefundPartially, tx); err != nil {
		return nil, err
	}
	return d.gateway.(PartialRefunder).RefundPartially(ctx, tx, amount)
}

// Update changes the amount and the items of the payment to those of the
// invoice: see [Updater].
func (d Driver) Update(ctx context.Context, tx Transaction, inv Invoice) (*Receipt, error) {
	if err := d.check(OpUpdate, tx); err != nil {
		return nil, err
	}
	return d.gateway.(Updater).Update(ctx, tx, inv)
}
