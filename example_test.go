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

// A payment takes two steps via the director: Purchase, then Verify once
// the gateway sends the payer back. The local driver stands for any other
// here.
func Example() {
	ctx := context.Background()
	localDriver, err := local.New(local.Config{
		PageURL:     "https://shop.example/gopay/local",
		CallbackURL: "https://shop.example/payments/callback",
	})
	if err != nil {
		log.Fatal(err)
	}
	director, err := gopay.NewDirector(localDriver) // and the drivers of your other gateways
	if err != nil {
		log.Fatal(err)
	}

	// Register the payment via the driver of your config, keep its
	// transaction with the order, and send the payer to pay, with
	// checkout.Redirect.ServeHTTP for example.
	checkout, err := director.Via("local").Purchase(ctx, gopay.Invoice{Amount: gopay.Tomans(25000), OrderID: "order-42"})
	if err != nil {
		log.Fatal(err)
	}
	tx := checkout.Transaction
	fmt.Println("pay", tx.Amount, "for", tx.OrderID, "with a", checkout.Redirect.Method)

	// The payer pays, and the gateway sends them back to the callback URL,
	// whose handler reads the parameters with gopay.CallbackParams: here
	// those of the local page.
	params := url.Values{"transactionId": {tx.ID}}

	// Verify via the driver that took the payment.
	receipt, err := director.Via(tx.Gateway).Verify(ctx, tx, params)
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

// The director holds the drivers of all of your gateways, and Via chooses
// one by its name, such as one of your config: to switch to another driver,
// change the name, not the code.
func ExampleDirector() {
	localDriver, err := local.New(local.Config{PageURL: "https://shop.example/gopay/local"})
	if err != nil {
		log.Fatal(err)
	}
	zarinpalDriver, err := zarinpal.New(zarinpal.Config{MerchantID: "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"})
	if err != nil {
		log.Fatal(err)
	}
	director, err := gopay.NewDirector(localDriver, zarinpalDriver)
	if err != nil {
		log.Fatal(err)
	}

	// The driver of your config, before and after a switch.
	for _, name := range []string{"local", "zarinpal"} {
		driver := director.Via(name)
		fmt.Println(driver.Name(), "refunds:", driver.Supports(gopay.OpRefund))
	}
	// Output:
	// local refunds: false
	// zarinpal refunds: true
}

// The callback handler verifies the payment with the parameters the
// gateway sent the payer back with.
func ExampleCallbackParams() {
	var director *gopay.Director                           // the director of your drivers
	var transaction func(*http.Request) gopay.Transaction  // the transaction kept at the purchase
	var fulfil func(context.Context, *gopay.Receipt) error // what the shop does for a paid order

	http.HandleFunc("/payments/callback", func(w http.ResponseWriter, r *http.Request) {
		params, err := gopay.CallbackParams(r)
		if err != nil {
			http.Error(w, "the callback could not be read", http.StatusBadRequest)
			return
		}
		tx := transaction(r)
		receipt, err := director.Via(tx.Gateway).Verify(r.Context(), tx, params)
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

// Check a feature before you use it: the driver of a payment may not have
// it, now or after a switch to another driver.
func ExampleDriver_Supports() {
	var director *gopay.Director // the director of your drivers
	var tx gopay.Transaction     // a payment, as the receipt of its verification has it
	ctx := context.Background()

	driver := director.Via(tx.Gateway)
	if !driver.Supports(gopay.OpRefund) {
		fmt.Println(driver.Name(), "takes no refunds")
		return
	}
	receipt, err := driver.Refund(ctx, tx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("refunded", receipt.Amount)
}

// The errors of the drivers are an *Error, with the code and the message of
// the gateway.
func ExampleError() {
	localDriver, err := local.New(local.Config{PageURL: "https://shop.example/gopay/local", CallbackURL: "https://shop.example/callback"})
	if err != nil {
		log.Fatal(err)
	}
	director, err := gopay.NewDirector(localDriver)
	if err != nil {
		log.Fatal(err)
	}

	_, err = director.Via("local").Purchase(context.Background(), gopay.Invoice{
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
