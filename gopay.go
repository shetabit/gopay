package gopay

import (
	"context"
	"net/url"
)

// Gateway is the driver of a payment gateway: each package of the gateway
// directory has one. Give the drivers to a [Director], and make the payments
// via it.
//
// A Gateway keeps no state between payments, and is safe for concurrent use
// by multiple goroutines.
type Gateway interface {
	// Name returns the name of the gateway, such as "zarinpal": the name its
	// transactions and its errors carry, and a Director chooses it by.
	Name() string

	// Purchase registers a payment of the invoice with the gateway. Keep the
	// transaction of the checkout to verify the payment, and send the payer
	// to the gateway with its redirect.
	Purchase(ctx context.Context, inv Invoice) (*Checkout, error)

	// Verify confirms that the payer paid the transaction, once the gateway
	// sent them back to the callback URL. params are the parameters of that
	// request: see [CallbackParams].
	//
	// Verify fails with an error that wraps ErrAlreadyVerified for a payment
	// it verified before, and then returns the receipt of the payment as
	// well, if the gateway told what it needs.
	Verify(ctx context.Context, tx Transaction, params url.Values) (*Receipt, error)
}

// Inquirer is a Gateway that tells the status of a payment.
type Inquirer interface {
	Inquire(ctx context.Context, tx Transaction) (*Inquiry, error)
}

// EligibilityChecker is a Gateway that tells whether the payer can pay an
// invoice through it, such as a buy now, pay later gateway, which pays only
// those it gives credit to.
type EligibilityChecker interface {
	CheckEligibility(ctx context.Context, inv Invoice) (*Eligibility, error)
}

// Settler is a Gateway that pays the merchant only for verified payments that
// are settled.
type Settler interface {
	Settle(ctx context.Context, tx Transaction) (*Receipt, error)
}

// Canceler is a Gateway that cancels payments before they are settled.
type Canceler interface {
	Cancel(ctx context.Context, tx Transaction) (*Receipt, error)
}

// Refunder is a Gateway that gives the payer back the whole amount of a
// payment.
type Refunder interface {
	Refund(ctx context.Context, tx Transaction) (*Receipt, error)
}

// PartialRefunder is a Gateway that gives the payer back a part of the amount
// of a payment.
type PartialRefunder interface {
	RefundPartially(ctx context.Context, tx Transaction, amount Money) (*Receipt, error)
}

// Updater is a Gateway that changes the amount and the items of a payment
// before it is settled, such as when an item cannot be delivered.
type Updater interface {
	Update(ctx context.Context, tx Transaction, inv Invoice) (*Receipt, error)
}

// Invoice is what the payer is asked to pay.
type Invoice struct {
	// Amount is the sum to pay.
	Amount Money

	// OrderID identifies the order in your system. A gateway that takes only
	// numbers is given a number derived from it. Empty means a random id.
	OrderID string

	// Description tells the payer what they pay for. Empty means the
	// description of the gateway's config.
	Description string

	// CallbackURL is where the gateway sends the payer back to. Empty means
	// the callback URL of the gateway's config.
	CallbackURL string

	// Payer tells who pays, to the gateways that take it.
	Payer Payer

	// Items are what the payer buys, for the gateways that need them, such as
	// the buy now, pay later gateways.
	Items []Item

	// Options are settings only some gateways take: each gateway's package
	// tells its own. A gateway refuses an invoice with an option it does not
	// take, with ErrUnsupportedOption.
	Options []Option
}

// Payer tells who pays an invoice.
type Payer struct {
	ID           string   // the payer's id in your system
	Name         string   // the payer's full name
	Mobile       string   // the payer's mobile number, such as 09121234567
	Email        string   // the payer's email address
	NationalCode string   // the payer's Iranian national code
	Cards        []string // the only card numbers to take the payment from, where the gateway can limit them
}

// Item is something the payer buys.
type Item struct {
	ID       string
	Name     string
	Category string
	URL      string // the page of the item in your shop
	Quantity int
	Price    Money // the price of one
}

// Option is a setting of an invoice only some gateway takes, such as the
// wages of zarinpal. Each gateway's package documents the options it takes.
type Option interface {
	// Gateway returns the name of the gateway that takes the option.
	Gateway() string
}

// Checkout is a payment that the gateway waits for the payer to make.
type Checkout struct {
	Transaction Transaction // keep it, to verify the payment
	Redirect    Redirect    // send the payer to the gateway with it
}

// Transaction is a payment that a gateway registered. Keep it after the
// purchase: Verify needs it, and so do the other operations of the gateway.
type Transaction struct {
	Gateway string `json:"gateway"` // the name of the gateway, such as "zarinpal"
	ID      string `json:"id"`      // the gateway's id of the payment, such as a token or an authority
	OrderID string `json:"orderId"` // the id of the order, as the invoice had it or as it was generated
	Amount  Money  `json:"amount"`

	// ReferenceID is the gateway's reference of the payment, once verified:
	// the number a payer gives to their bank to find it. Verify sets it, and
	// some gateways need it to settle or to refund the payment.
	ReferenceID string `json:"referenceId,omitempty"`

	// Kind is the gateway's kind of the payment, for a gateway whose other
	// operations need it, such as the ticket type of Digipay. Purchase sets
	// it, and Verify may change it.
	Kind string `json:"kind,omitempty"`
}

// Receipt tells that a payment was made, or that an operation on it was done.
type Receipt struct {
	Transaction                   // the payment, with its ReferenceID
	Card        string            `json:"card,omitempty"`    // the masked number of the card paid with, if the gateway told it
	Details     map[string]string `json:"details,omitempty"` // what else the gateway told, by its own names
}

// Status is the state of a payment at a gateway.
type Status string

// The states of a payment.
const (
	StatusPending  Status = "pending"  // waiting for the payer
	StatusPaid     Status = "paid"     // paid, but not verified yet
	StatusVerified Status = "verified" // verified, but not settled yet
	StatusSettled  Status = "settled"  // done: the merchant gets the money
	StatusCanceled Status = "canceled" // canceled before it was settled
	StatusRefunded Status = "refunded" // given back to the payer
	StatusFailed   Status = "failed"   // not paid
	StatusUnknown  Status = "unknown"  // a state of the gateway this package does not know
)

// Inquiry is the state of a payment, as a gateway told it.
type Inquiry struct {
	Gateway string            `json:"gateway"`
	Status  Status            `json:"status"`
	Details map[string]string `json:"details,omitempty"` // what else the gateway told, by its own names
}

// Eligibility tells whether a payer can pay an invoice through a gateway.
type Eligibility struct {
	Gateway     string            `json:"gateway"`
	Eligible    bool              `json:"eligible"`
	Title       string            `json:"title,omitempty"`       // the gateway's title of its offer, to show the payer
	Description string            `json:"description,omitempty"` // the gateway's description of its offer
	Details     map[string]string `json:"details,omitempty"`     // what else the gateway told, by its own names
}
