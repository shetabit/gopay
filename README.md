# Go Payment Gateway

[![Go Reference](https://pkg.go.dev/badge/github.com/shetabit/gopay.svg)](https://pkg.go.dev/github.com/shetabit/gopay)
[![CI](https://github.com/shetabit/gopay/actions/workflows/ci.yml/badge.svg)](https://github.com/shetabit/gopay/actions/workflows/ci.yml)

This is a Go package for payment gateway integration. This package supports `Go 1.26+`, and depends only on the
standard library and `golang.org/x/crypto` (for the `nano` driver).

> This package works with multiple drivers, and you can create custom drivers if you can't find them in the
> [current drivers list](#list-of-available-drivers) (below list).

# List of contents

- [Go Payment Gateway](#go-payment-gateway)
- [List of contents](#list-of-contents)
- [List of available drivers](#list-of-available-drivers)
  - [Install](#install)
  - [Configure](#configure)
  - [How to use](#how-to-use)
    - [Working with invoices](#working-with-invoices)
    - [Purchase invoice](#purchase-invoice)
    - [Pay invoice](#pay-invoice)
    - [Verify payment](#verify-payment)
    - [Optional features](#optional-features)
    - [Errors](#errors)
    - [Useful methods](#useful-methods)
    - [Create custom drivers](#create-custom-drivers)
  - [Local driver (for development)](#local-driver)
  - [Testing](#testing)
  - [License](#license)

# List of available drivers

| Driver | Gateway | Optional features | Invoice options |
|---|---|---|---|
| `aqayepardakht` | [Aqayepardakht](https://aqayepardakht.ir) | | |
| `asanpardakht` | [Asan Pardakht](https://asanpardakht.ir) | Cancel, Refund | |
| `atipay` | [Atipay](https://atipay.net) | | |
| `azki` | [Azki](https://azkivam.com), in installments | Inquire | |
| `bajet` | [JetPay of Bajet](https://mybajet.ir), on credit | Inquire | `Basket` |
| `behpardakht` | [Behpardakht Mellat](https://behpardakht.com) | | `Shares` |
| `bitpay` | [Bitpay](https://bitpay.ir) | | |
| `cryptomus` | [Cryptomus](https://cryptomus.com), in cryptocurrencies | Inquire | |
| `daracard` | [Daracard](https://daracard.co) | | |
| `digify` | Digify | | `Discount`, `Items` |
| `digipay` | [Digipay](https://mydigipay.com): card, wallet, installments | Refund, RefundPartially | `TicketType`, `Agent`, `PreferredGateway`, `Basket`, `Splits` |
| `etebarino` | [Etebarino](https://etebarino.com), on credit | | `Items` |
| `fanavacard` | [Fanava Card](https://fanavacard.ir) | Refund | |
| `gooyapay` | [Gooyapay](https://gooyapay.ir) | | |
| `irandargah` | [IranDargah](https://irandargah.com) | | |
| `irankish` | [Irankish](https://irankish.com) | | |
| `jibit` | [Jibit](https://jibit.ir) | | `Wage`, `CheckPayerMobile` |
| `local` | for development and tests: see [Local driver](#local-driver) | | `Fail` |
| `minipay` | [Minipay](https://minipay.me), in installments | | |
| `nano` | [Nano](https://nano.org) (XNO), with no third party | | |
| `nextpay` | [NextPay](https://nextpay.org) | | `CustomFields` |
| `novinopay` | [Novinopay](https://novinopay.com) | | |
| `omidpay` | [OmidPay](https://omidpayment.ir) of Sayan Card | | |
| `panapal` | [Panapal](https://paanapardakht.com) | | |
| `parsian` | [Parsian](https://pec.ir) | | |
| `parspal` | [ParsPal](https://parspal.com) | | |
| `pasargad` | [Pasargad](https://pep.co.ir) | | |
| `payfa` | [Payfa](https://payfa.com) | | |
| `paypal` | [PayPal](https://paypal.com) | Inquire, Refund, RefundPartially | |
| `payping` | [PayPing](https://payping.ir) | | |
| `paystar` | [Paystar](https://paystar.ir) | | |
| `pna` | [Pardakht Novin Arian](https://pna.co.ir) | | |
| `poolam` | [Poolam](https://poolam.ir) | | |
| `rayanpay` | [Rayanpay](https://rayanpay.com) | | |
| `refah` | [Refah Bank](https://refah-bank.ir) | | |
| `sadad` | [Sadad](https://sadadpsp.ir) of Bank Melli | | `PaymentIdentity`, `MultiIdentity` |
| `saman` | [Saman](https://sep.ir), its SOAP services | Refund, RefundPartially | |
| `sep` | [Saman Electronic Payment](https://sep.ir), its REST API | Refund | `ResNums` |
| `sepehr` | [Sepehr](https://sepehrpay.com) of Bank Saderat | | |
| `sepordeh` | [Sepordeh](https://sepordeh.com) | | |
| `shepa` | [Shepa](https://shepa.com) | | |
| `sizpay` | [Sizpay](https://sizpay.ir) | | |
| `skrill` | [Skrill](https://www.skrill.com) | Inquire | |
| `snapppay` | [Snapp Pay](https://snapppay.ir), in installments | Inquire, CheckEligibility, Settle, Cancel, Refund, Update | `Cart` |
| `stripe` | [Stripe](https://stripe.com), its hosted checkout | Inquire, Cancel, Refund, RefundPartially | |
| `toman` | [Toman](https://toman.ir), in escrow | | `Deal` |
| `torobpay` | [Torob Pay](https://torobpay.com), on credit | Inquire, CheckEligibility, Settle, Cancel, Refund, Update | `Cart`, `Customer` |
| `vandar` | [Vandar](https://vandar.io) | | |
| `xendit` | [Xendit](https://xendit.co) | Inquire, Cancel | |
| `yekpay` | [Yekpay](https://yekpay.com), in foreign currencies | | `Customer` |
| `zarinpal` | [Zarinpal](https://www.zarinpal.com) | Inquire, Refund | `Wages` |
| `zibal` | [Zibal](https://zibal.ir) | Inquire | |

The name of a driver is the name of its package, `github.com/shetabit/gopay/gateway/<driver>`, and the name `Via`
takes. The documentation of each package tells what its config needs, what its callback sends and what its options
do.

> You can create your own custom drivers if one does not exist in the list, read the
> [Create custom drivers](#create-custom-drivers) section.

## Install

```bash
go get github.com/shetabit/gopay
```

## Configure

a. Make the driver of each gateway you use with the `New` of its package, and fill the credentials of the gateway in
its `Config`.

```go
import (
	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sep"
	"github.com/shetabit/gopay/gateway/zarinpal"
)

zarinpalDriver, err := zarinpal.New(zarinpal.Config{
	MerchantID:  "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
	CallbackURL: "https://yoursite.com/payments/callback",
	Description: "payment in my shop",
})
if err != nil {
	return err
}

sepDriver, err := sep.New(sep.Config{
	TerminalID:  "your terminal id",
	CallbackURL: "https://yoursite.com/payments/callback",
})
if err != nil {
	return err
}
```

b. Give all of your drivers to a `Director`:

```go
director, err := gopay.NewDirector(zarinpalDriver, sepDriver)
if err != nil {
	return err
}
```

c. Choose the driver of your payments by its name, and keep that name in your config, so that you don't have to
specify it everywhere. To switch to another driver later, you only change the name: your code stays the same.

```go
// Eg. if you want to use zarinpal.
paymentDriver := "zarinpal" // from your config

checkout, err := director.Via(paymentDriver).Purchase(ctx, invoice)
```

Make every payment via the director, rather than with the driver of a package: a driver of a package ties your code to
its gateway, while the director lets every payment go through any of your drivers.

Make the director once, when your application starts, and share it: it keeps no state between payments, and it is
safe for concurrent use.

## How to use

Your `Invoice` holds your payment details, so initially we'll talk about `gopay.Invoice`.

#### Working with invoices

Before doing anything, you need an invoice:

```go
invoice := gopay.Invoice{
	// The sum to pay.
	Amount: gopay.Tomans(1000),

	// The id of the order in your system. Empty means a random id.
	OrderID: "1234",

	// What the payer pays for. Empty means the description of the config of the driver.
	Description: "two books",

	// Where the gateway sends the payer back to. Empty means the callback URL of the config of the driver.
	CallbackURL: "https://yoursite.com/payments/callback?order=1234",

	// Who pays, for the gateways that take it.
	Payer: gopay.Payer{Name: "Ali Rezaei", Mobile: "09121234567", Email: "ali@example.com"},

	// What the payer buys, for the gateways that need it, such as those that sell in installments.
	Items: []gopay.Item{{ID: "B1", Name: "a book", Quantity: 2, Price: gopay.Tomans(500)}},
}
```

Available fields:

- `Amount`: the sum to pay, a `gopay.Money`
- `OrderID`: the id of the order in your system
- `Description`: what the payer pays for
- `CallbackURL`: where the gateway sends the payer back to
- `Payer`: who pays: `ID`, `Name`, `Mobile`, `Email`, `NationalCode`, and `Cards`, the only card numbers to take the
  payment from, where the gateway can limit them
- `Items`: what the payer buys: `ID`, `Name`, `Category`, `URL`, `Quantity` and `Price`, the price of one
- `Options`: the settings that only one driver takes

Amounts are `gopay.Money`: an `int64` in the smallest unit of a currency, so that no float rounds them.
`gopay.Tomans(n)` and `gopay.Rials(n)` make the amounts of Iran:

```go
gopay.Tomans(25_000)                           // 250,000 rials
gopay.Money{Value: 1050, Currency: gopay.USD}  // 10.50 dollars
m, err := gopay.ParseMoney("10.50", gopay.EUR) // 1050 cents
```

Every driver converts the amount for its gateway. A driver fails with `ErrInvalidAmount` for an amount in a currency
it does not take, and one that takes tomans for an amount that is not a whole number of tomans, rather than rounding
it.

What only one driver takes is an option of the invoice, a type of the package of the driver, such as the wages of
zarinpal. The [list of drivers](#list-of-available-drivers) names the options of each:

```go
invoice.Options = []gopay.Option{zarinpal.Wages{
	{IBAN: "IR000000000000000000000000", Amount: gopay.Tomans(100), Description: "the commission"},
}}
```

Some gateways only take a number as the order id of a payment: behpardakht, etebarino, parsian, pasargad, pna, refah
and sadad. They get the `OrderID` as it is when it is a whole number of at most 18 digits, and any other as a 15 digit
number derived from it, the same every time. To see your own id at the gateway, give the invoice a numeric id, a new
one for every payment: many of these gateways refuse an order id they have seen before, even when its payment failed.

#### Purchase invoice

In order to pay the invoice, we need its transaction. We purchase the invoice via the director to get it:

```go
checkout, err := director.Via(paymentDriver).Purchase(ctx, invoice)
if err != nil {
	return err
}

// Store the transaction with the order, as we need it to verify the payment in the future.
// It encodes to JSON, and its Gateway is the name of the driver that took the payment.
saveTransaction(checkout.Transaction)
```

When the gateway refuses the payment, `Purchase` fails with a `*gopay.Error` that has the code and the message of the
gateway.

#### Pay invoice

After purchasing the invoice, we can redirect the user to the bank payment page:

```go
// Send the payer to the gateway from your handler. A GET redirect is answered with 303 See Other,
// and a POST redirect with a page that posts the form.
checkout.Redirect.ServeHTTP(w, r)

// Or give the redirect to your app as JSON, {"method", "url", "fields"}, and let it send the payer there.
json.NewEncoder(w).Encode(checkout.Redirect)

// Or write the page that sends the payer there.
checkout.Redirect.WriteHTML(w)
```

#### Verify payment

When the user has completed the payment, the bank redirects them to your callback URL, then you need to **verify your
payment** in order to ensure the `invoice` has been **paid**.

Verify the payment via the driver of its transaction, `tx.Gateway`, rather than via the driver of your config: a
payment then reaches the driver that took it, even after you switched to another driver.

```go
http.HandleFunc("/payments/callback", func(w http.ResponseWriter, r *http.Request) {
	// The parameters the gateway sent the payer back with, from the query or the body.
	params, err := gopay.CallbackParams(r)
	if err != nil {
		http.Error(w, "bad callback", http.StatusBadRequest)
		return
	}

	// The transaction we stored at the purchase.
	tx := loadTransaction(r.URL.Query().Get("order"))

	receipt, err := director.Via(tx.Gateway).Verify(r.Context(), tx, params)
	switch {
	case errors.Is(err, gopay.ErrAlreadyVerified):
		// The payer reloaded the callback: the order is paid already.
	case errors.Is(err, gopay.ErrPending):
		// The outcome is not known yet: verify the payment again later.
	case errors.Is(err, gopay.ErrNotPaid):
		// The payer canceled, or the bank declined the payment.
	case err != nil:
		// Another failure: see the *gopay.Error.
	default:
		// The transaction of the receipt has the reference id of the payment, which the
		// optional features need: store it in place of the one of the purchase.
		saveTransaction(receipt.Transaction)

		// You can show the reference id of the payment to the user.
		fmt.Fprintln(w, "paid, reference", receipt.ReferenceID)
	}
})
```

The receipt has the reference id of the payment, `ReferenceID`, the masked number of the card it was paid with,
`Card`, when the gateway tells it, and all else the gateway told, by its own names, in `Details`.

`Verify` checks what the callback says against the transaction it is given: the id, the order and the amount, where
the gateway tells them. A callback of another payment fails with `ErrMismatch`, rather than verifying the payment it
names.

#### Optional features

Besides purchase and verify, some gateways can do more: look a payment up, settle it, refund it, and so on. These are
the optional features of the drivers. The driver that `Via` returns has a method for each, so your code stays the same
whatever the driver.

| Feature | Method | What it does | Drivers |
|---|---|---|---|
| `gopay.OpInquire` | `Inquire(ctx, tx) (*Inquiry, error)` | Asks the gateway for the status of the payment, without changing it. | azki, bajet, cryptomus, paypal, skrill, snapppay, stripe, torobpay, xendit, zarinpal, zibal |
| `gopay.OpCheckEligibility` | `CheckEligibility(ctx, invoice) (*Eligibility, error)` | Asks the gateway, before the purchase, whether the payer can pay the invoice through it. | snapppay, torobpay |
| `gopay.OpSettle` | `Settle(ctx, tx) (*Receipt, error)` | Settles a verified payment, so that the gateway pays the merchant. | snapppay, torobpay |
| `gopay.OpCancel` | `Cancel(ctx, tx) (*Receipt, error)` | Cancels a payment before it is settled. | asanpardakht, snapppay, stripe, torobpay, xendit |
| `gopay.OpRefund` | `Refund(ctx, tx) (*Receipt, error)` | Gives the whole amount of a payment back to the payer. | asanpardakht, digipay, fanavacard, paypal, saman, sep, snapppay, stripe, torobpay, zarinpal |
| `gopay.OpRefundPartially` | `RefundPartially(ctx, tx, amount) (*Receipt, error)` | Gives a part of a payment back to the payer. | digipay, paypal, saman, stripe |
| `gopay.OpUpdate` | `Update(ctx, tx, invoice) (*Receipt, error)` | Changes the amount and the items of a verified payment before it is settled, for example when an item cannot be delivered. | snapppay, torobpay |

##### Check a feature before you use it

Not every driver supports every feature, and the driver of your payments may change later. Ask the driver first:

```go
if driver := director.Via("snapppay"); driver.Supports(gopay.OpCheckEligibility) {
	eligibility, err := driver.CheckEligibility(ctx, invoice)
	if err != nil {
		return err
	}

	if eligibility.Eligible {
		fmt.Println(eligibility.Title) // The offer of the gateway, for example "pay in 4 installments".
	}
}
```

`Supports` only looks at the driver: it never sends a request to the gateway. Using a feature that the driver does not
support fails with `errors.ErrUnsupported`, before anything is sent to the gateway. When the gateway refuses a
feature, the method fails with a `*gopay.Error` that has the code and the message of the gateway.

##### Use a feature

A feature finds the payment by its transaction. Store the transaction of the receipt after the verification: it has
the reference id that some gateways need. Then use the feature via the driver of the transaction:

```go
// Later, in another request.
tx := loadTransaction(orderID)
driver := director.Via(tx.Gateway)

// The order can not be shipped: give the money back.
if driver.Supports(gopay.OpRefund) {
	receipt, err := driver.Refund(ctx, tx)
	...
}

// Or give 300 tomans of it back, where the driver can give a part back.
if driver.Supports(gopay.OpRefundPartially) {
	receipt, err := driver.RefundPartially(ctx, tx, gopay.Tomans(300))
	...
}
```

`Inquire` returns an `Inquiry`. Its `Status` is the same for every driver: `StatusPending`, `StatusPaid`,
`StatusVerified`, `StatusSettled`, `StatusCanceled`, `StatusRefunded`, `StatusFailed` or `StatusUnknown`. Its
`Details` hold the answer of the gateway, as it is.

```go
if driver.Supports(gopay.OpInquire) {
	inquiry, err := driver.Inquire(ctx, tx)
	if err != nil {
		return err
	}

	if inquiry.Status == gopay.StatusPaid {
		// The payer paid, but the payment is not verified yet.
	}
}
```

`CheckEligibility` returns an `Eligibility` (`Eligible`, `Title`, `Description` and the answer of the gateway in its
`Details`). The other features return a receipt, like `Verify` does, with the answer of the gateway in its `Details`.

##### Notes on the drivers

- The documentation of the package of each driver tells what its features need, such as the `ReferenceID` that the
  receipt of the verification gives the transaction.
- **digipay**: Digipay pays the merchant for a payment in installments once its goods are delivered. Tell it with the
  `Deliver` method of the `digipay` driver, which is not a feature of the director.

##### Keep your code ready for another driver

The director is made so that you can switch to another driver later without rewriting your code:

- Make every payment via the director, with the name of the driver in your config, rather than with the driver of a
  package.
- Verify a payment and use its features via `tx.Gateway`, the driver that took it, so that the payments made before a
  switch still reach their driver.
- Store the transaction of every payment, and the one of its receipt once verified: the features need it, whichever
  driver it is.
- Check `Supports` before you use a feature, or test the error for `errors.ErrUnsupported`, so that a driver without
  the feature does not break your flow.
- Decide on the errors of the package and on the `Status` of an inquiry, not on the codes and the details of a
  gateway: they are different for every gateway.
- Give amounts as `gopay.Money`, as everywhere in the package: the drivers convert them for their gateway.
- Add the options of a driver only to an invoice that goes via that driver: any other driver refuses them with
  `ErrUnsupportedOption`.

#### Errors

Every error is a `*gopay.Error`, with the name of the driver, the operation, and the code and the message of the
gateway:

```go
var e *gopay.Error
if errors.As(err, &e) {
	log.Printf("%s %s failed: code %s: %s", e.Gateway, e.Op, e.Code, e.Message)
}
```

It wraps one of these errors when one tells what happened. Test for them with `errors.Is`:

| Error | Means |
|---|---|
| `gopay.ErrAlreadyVerified` | The gateway verified the payment before, for example when the payer reloads the callback. `Verify` returns the receipt along with it, when the gateway tells what it needs. |
| `gopay.ErrPending` | The outcome of the payment is not known yet, for example because the gateway did not answer: verify it again later. |
| `gopay.ErrNotPaid` | The payer canceled the payment, or their bank declined it. |
| `gopay.ErrMismatch` | The callback or the gateway reported another payment than the transaction, or the transaction is of another driver. |
| `gopay.ErrInvalidAmount` | An amount the driver cannot take. |
| `gopay.ErrUnsupportedOption` | The invoice has an option of another driver. |
| `gopay.ErrMissingData` | The transaction, the invoice or the callback lacks something the gateway needs. |
| `gopay.ErrUnknownGateway` | The director has no driver of the name. |
| `errors.ErrUnsupported` | The driver does not support the feature. |

#### Useful methods

- ###### `Via`: change the driver on the fly

  ```go
  checkout, err := director.Via("sep").Purchase(ctx, invoice)
  ```

  Every operation via a name that the director has no driver of fails with `ErrUnknownGateway`.

- ###### `Name`: the name of the driver

  ```go
  driver := director.Via(paymentDriver)
  log.Printf("the payments go via %s", driver.Name())
  ```

- ###### `CallbackURL`: change the callback URL of one payment

  ```go
  invoice.CallbackURL = "https://yoursite.com/payments/callback?order=1234"
  checkout, err := director.Via(paymentDriver).Purchase(ctx, invoice)
  ```

- ###### `CallbackParams`: read the parameters of the callback

  It reads the query of the request, and its form or the fields of its JSON object:

  ```go
  params, err := gopay.CallbackParams(r)
  ```

#### Create custom drivers

A driver is any type with the methods of `gopay.Gateway`: `Name`, `Purchase` and `Verify`.

Eg. you write the driver of your gateway in a package `mygateway`:

```go
package mygateway

import (
	"context"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
)

// Gateway is the driver of my gateway.
type Gateway struct {
	MerchantID string
}

// Name returns the name of the driver, which Via takes.
func (g *Gateway) Name() string { return "mygateway" }

// Purchase registers the payment with the gateway, and tells how to send the payer there.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	// Ask the gateway for a payment of inv.Amount, and get its token.
	token := ...

	return &gopay.Checkout{
		Transaction: gopay.Transaction{Gateway: g.Name(), ID: token, OrderID: inv.OrderID, Amount: inv.Amount},
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: "https://mygateway.example/pay/" + token},
	}, nil
}

// Verify confirms that the payer paid the transaction, with the parameters of the callback.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if params.Get("status") != "OK" {
		return nil, &gopay.Error{Gateway: g.Name(), Op: gopay.OpVerify, Err: gopay.ErrNotPaid}
	}

	// Ask the gateway to verify tx.ID, and get the reference of the payment.
	tx.ReferenceID = ...

	return &gopay.Receipt{Transaction: tx}, nil
}
```

Then give it to the director along with your other drivers, and use it like any of them:

```go
director, err := gopay.NewDirector(zarinpalDriver, &mygateway.Gateway{MerchantID: "..."})
if err != nil {
	return err
}

checkout, err := director.Via("mygateway").Purchase(ctx, invoice)
```

- Return every failure as a `*gopay.Error` that wraps the error of the package that tells what happened, such as
  `gopay.ErrNotPaid`: the code that uses the director then handles your driver like any other.
- To support an optional feature, add its method: `Refund(ctx, tx)` makes your driver a `gopay.Refunder`, so that
  `Supports(gopay.OpRefund)` is true. The interfaces are `Inquirer`, `EligibilityChecker`, `Settler`, `Canceler`,
  `Refunder`, `PartialRefunder` and `Updater`.
- Keep no state between payments: the director shares your driver between all of them, and between goroutines.

## Local driver

`local` driver can simulate the payment flow of a real gateway for development purpose. It serves its own payment page,
with a pay and a cancel button that simulate the corresponding actions of a real gateway, and send the payer back to
the callback URL.

Mount it at its page URL, and give it to the director like any other driver:

```go
localDriver, err := local.New(local.Config{
	PageURL:     "/gopay/local", // where the driver serves its payment page
	CallbackURL: "https://yoursite.com/payments/callback",
})
if err != nil {
	return err
}
mux.Handle("/gopay/local", localDriver)

director, err := gopay.NewDirector(localDriver, zarinpalDriver)
```

Payment can be initiated like any other driver:

```go
checkout, err := director.Via("local").Purchase(ctx, gopay.Invoice{Amount: gopay.Tomans(10_000)})
if err != nil {
	return err
}
checkout.Redirect.ServeHTTP(w, r)
```

Payment can be verified after receiving the callback request:

```go
receipt, err := director.Via(tx.Gateway).Verify(ctx, tx, params)
```

In case of a successful payment, the `Details` of the receipt have the `orderId` and the `referenceNo` of the payment.
In case of a canceled payment, `Verify` fails with `gopay.ErrNotPaid`, to simulate the failed verification of a
gateway.

- ###### `options`

  ```go
  // Makes the purchase fail with the message, to simulate a gateway that can not start the payment.
  invoice.Options = []gopay.Option{local.Fail("custom message to describe the error")}
  ```

- ###### `appearance`

  The texts of the payment page can be customized in the config of the driver. Empty texts are the default ones, in
  Persian.

  ```go
  local.Config{
  	PageURL:     "/gopay/local",
  	CallbackURL: "https://yoursite.com/payments/callback",

  	// main title of the page
  	Title: "Test gateway",

  	// a description to show under the title for more clarification
  	Description: "This gateway is for using in development environments only.",

  	// custom label to show as order No.
  	OrderLabel: "Order No.",

  	// custom label to show as payable amount
  	AmountLabel: "Payable amount",

  	// custom label of the button of a successful payment
  	PayButton: "Successful Payment",

  	// custom label of the button that cancels the payment
  	CancelButton: "Cancel Payment",
  }
  ```

Do not use the local driver in production: anyone can pay with it.

## Testing

Every pull request and every push to `main` is checked by [GitHub Actions](https://github.com/shetabit/gopay/actions):
the tests run on Go 1.26 and 1.27 with the race detector and in a random order, and the code is checked with `go vet`,
`gofmt`, `go mod tidy`, staticcheck and govulncheck.

The drivers are tested without touching the network: the tests answer their HTTP calls from a fake gateway, and check
the requests they send along the way.

You can run the same checks locally:

```bash
go test -race ./...                                    # run the tests
go vet ./...                                           # vet the code
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./... # run static analysis
```

## License

The MIT License (MIT). Please see [License File](LICENSE) for more information.
