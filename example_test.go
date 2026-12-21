package gopay_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/local"
	"github.com/shetabit/gopay/gateway/zarinpal"
)

// A payment takes two steps: Purchase, then Verify once the gateway sends
// the payer back. The local gateway stands for any other here.
func Example() {
	ctx := context.Background()
	g, err := local.New(local.Config{
		PageURL:     "https://shop.example/gopay/local",
		CallbackURL: "https://shop.example/payments/callback",
	})
	if err != nil {
		log.Fatal(err)
	}

	// Register the payment, keep its transaction with the order, and send
	// the payer to pay, with checkout.Redirect.ServeHTTP for example.
	checkout, err := g.Purchase(ctx, gopay.Invoice{Amount: gopay.Tomans(25000), OrderID: "order-42"})
	if err != nil {
		log.Fatal(err)
	}
	tx := checkout.Transaction
	fmt.Println("pay", tx.Amount, "for", tx.OrderID, "with a", checkout.Redirect.Method)

	// The payer pays, and the gateway sends them back to the callback URL,
	// whose handler reads the parameters with gopay.CallbackParams: here
	// those of the local page.
	params := url.Values{"transactionId": {tx.ID}}

	receipt, err := g.Verify(ctx, tx, params)
	switch {
	case errors.Is(err, gopay.ErrAlreadyVerified):
		fmt.Println("verified before")
	case errors.Is(err, gopay.ErrNotPaid):
		fmt.Println("not paid")
	case err != nil:
		log.Fatal(err)
	default:
		fmt.Println("paid", receipt.Amount, "for", receipt.OrderID)
	}
	// Output:
	// pay 250000 IRR for order-42 with a GET
	// paid 250000 IRR for order-42
}

// A director holds the gateways of a shop, and Via chooses one by its name,
// such as one of the config, so that a switch of the gateway changes no
// code.
func ExampleDirector() {
	ctx := context.Background()
	localGateway, err := local.New(local.Config{
		PageURL:     "https://shop.example/gopay/local",
		CallbackURL: "https://shop.example/payments/callback",
	})
	if err != nil {
		log.Fatal(err)
	}
	zarinpalGateway, err := zarinpal.New(zarinpal.Config{MerchantID: "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"})
	if err != nil {
		log.Fatal(err)
	}
	director, err := gopay.NewDirector(localGateway, zarinpalGateway)
	if err != nil {
		log.Fatal(err)
	}

	checkout, err := director.Via("local").Purchase(ctx, gopay.Invoice{Amount: gopay.Tomans(25000), OrderID: "order-42"})
	if err != nil {
		log.Fatal(err)
	}
	tx := checkout.Transaction

	// Make the operations on a payment via the gateway that took it, so that
	// they still reach it after a switch to another gateway.
	receipt, err := director.Via(tx.Gateway).Verify(ctx, tx, url.Values{"transactionId": {tx.ID}})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("paid", receipt.Amount, "via", receipt.Gateway)

	// The local gateway does not refund, unlike zarinpal.
	fmt.Println(director.Via("local").Supports(gopay.OpRefund), director.Via("zarinpal").Supports(gopay.OpRefund))
	_, err = director.Via(tx.Gateway).Refund(ctx, tx)
	fmt.Println(errors.Is(err, errors.ErrUnsupported), err)
	// Output:
	// paid 250000 IRR via local
	// false true
	// true local: refund: unsupported operation
}

// The callback handler verifies the payment with the parameters the
// gateway sent the payer back with.
func ExampleCallbackParams() {
	var g gopay.Gateway                                    // the gateway of the purchase
	var transaction func(*http.Request) gopay.Transaction  // the transaction kept at the purchase
	var fulfil func(context.Context, *gopay.Receipt) error // what the shop does for a paid order

	http.HandleFunc("/payments/callback", func(w http.ResponseWriter, r *http.Request) {
		params, err := gopay.CallbackParams(r)
		if err != nil {
			http.Error(w, "the callback could not be read", http.StatusBadRequest)
			return
		}
		receipt, err := g.Verify(r.Context(), transaction(r), params)
		switch {
		case errors.Is(err, gopay.ErrAlreadyVerified):
			// A reload of the callback: the order is paid already.
			fmt.Fprintln(w, "paid")
		case errors.Is(err, gopay.ErrPending):
			// The outcome is not known yet: verify it again later.
			fmt.Fprintln(w, "waiting for the bank")
		case err != nil:
			fmt.Fprintln(w, "not paid")
		default:
			if err := fulfil(r.Context(), receipt); err != nil {
				http.Error(w, "the order could not be fulfilled", http.StatusInternalServerError)
				return
			}
			fmt.Fprintln(w, "paid, reference", receipt.ReferenceID)
		}
	})
}

// What a gateway can do besides Purchase and Verify is told by the
// interfaces it has.
func ExampleRefunder() {
	var g gopay.Gateway      // any gateway
	var tx gopay.Transaction // a payment it verified
	ctx := context.Background()

	refunder, ok := g.(gopay.Refunder)
	if !ok {
		fmt.Println("the gateway takes no refunds")
		return
	}
	receipt, err := refunder.Refund(ctx, tx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("refunded", receipt.Amount)
}

// The errors of the gateways are an *Error, with the code and the message
// of the gateway.
func ExampleError() {
	g, err := local.New(local.Config{PageURL: "https://shop.example/gopay/local", CallbackURL: "https://shop.example/callback"})
	if err != nil {
		log.Fatal(err)
	}

	_, err = g.Purchase(context.Background(), gopay.Invoice{
		Amount:  gopay.Tomans(25000),
		Options: []gopay.Option{local.Fail("the terminal is closed")},
	})

	var e *gopay.Error
	if errors.As(err, &e) {
		fmt.Printf("%s %s: %s\n", e.Gateway, e.Op, e.Message)
	}
	// Output:
	// local purchase: the terminal is closed
}
