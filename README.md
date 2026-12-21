# gopay

[![Go Reference](https://pkg.go.dev/badge/github.com/shetabit/gopay.svg)](https://pkg.go.dev/github.com/shetabit/gopay)
[![CI](https://github.com/shetabit/gopay/actions/workflows/ci.yml/badge.svg)](https://github.com/shetabit/gopay/actions/workflows/ci.yml)

Payments through the gateways of Iran and of the world, with one API: the Go
counterpart of [shetabit/multipay](https://github.com/shetabit/multipay), with
its 52 gateways.

```sh
go get github.com/shetabit/gopay
```

It needs Go 1.26 or newer, and depends only on the standard library and
`golang.org/x/crypto` (for the Nano gateway).

## Usage

A payment takes two steps: `Purchase` registers the invoice and sends the payer
to the gateway, and `Verify` confirms the payment once the gateway sends the
payer back.

```go
g, err := zarinpal.New(zarinpal.Config{
	MerchantID:  "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
	CallbackURL: "https://shop.example/payments/callback",
})
if err != nil {
	return err
}

// Register the payment, keep its transaction with the order, and send the
// payer to pay.
checkout, err := g.Purchase(ctx, gopay.Invoice{
	Amount:      gopay.Tomans(25_000),
	OrderID:     "order-42",
	Description: "two books",
	Payer:       gopay.Payer{Mobile: "09121234567"},
})
if err != nil {
	return err
}
save(order, checkout.Transaction)
checkout.Redirect.ServeHTTP(w, r) // or send checkout.Redirect as JSON to your app
```

The callback handler verifies the payment with the parameters the gateway sent
the payer back with:

```go
params, err := gopay.CallbackParams(r)
if err != nil {
	http.Error(w, "bad callback", http.StatusBadRequest)
	return
}
receipt, err := g.Verify(r.Context(), transactionOf(order), params)
switch {
case errors.Is(err, gopay.ErrAlreadyVerified):
	// The payer reloaded the callback: the order is paid already.
case errors.Is(err, gopay.ErrPending):
	// The outcome is not known yet: verify it again later.
case errors.Is(err, gopay.ErrNotPaid):
	// The payer canceled, or the bank declined the payment.
case err != nil:
	// Another failure: see the *gopay.Error.
default:
	fulfil(order, receipt.ReferenceID)
}
```

A gateway keeps no state between payments, so make it once and share it: it is
safe for concurrent use.

### More than purchase and verify

What else a gateway does is told by the interfaces it has:

```go
if refunder, ok := g.(gopay.Refunder); ok {
	receipt, err := refunder.Refund(ctx, tx)
	...
}
```

| Interface            | Method                                   |
|----------------------|------------------------------------------|
| `Inquirer`           | `Inquire(ctx, tx)`: the status of a payment |
| `EligibilityChecker` | `CheckEligibility(ctx, inv)`: whether the payer can pay through it, for the gateways that give credit |
| `Settler`            | `Settle(ctx, tx)`: pays the merchant for a verified payment |
| `Canceler`           | `Cancel(ctx, tx)`: cancels a payment before it is settled |
| `Refunder`           | `Refund(ctx, tx)`: gives the whole amount back |
| `PartialRefunder`    | `RefundPartially(ctx, tx, amount)`: gives a part of it back |
| `Updater`            | `Update(ctx, tx, inv)`: changes the amount and the items of a payment |

### Many gateways

A `Director` holds several gateways by their names, as the `Payment` of
multipay holds its drivers. `Via` chooses one by its name, so that the gateway
can be switched by a name in your config:

```go
director, err := gopay.NewDirector(zarinpalGateway, sepGateway, snapppayGateway)
if err != nil {
	return err
}

checkout, err := director.Via(cfg.Gateway).Purchase(ctx, inv)
...

// Make the operations on a payment via the gateway that took it, so that they
// still reach it after a switch to another gateway.
receipt, err := director.Via(tx.Gateway).Verify(ctx, tx, params)
```

The driver that `Via` returns has every operation: one its gateway does not
support fails with `errors.ErrUnsupported`, and `Supports` tells which it
supports:

```go
if driver := director.Via(tx.Gateway); driver.Supports(gopay.OpRefund) {
	receipt, err := driver.Refund(ctx, tx)
	...
}
```

Each gateway tells its name with `Name()`, such as `"zarinpal"`. A name the
director has no gateway of fails with `ErrUnknownGateway`, and a transaction of
another gateway with `ErrMismatch`.

### Amounts

Amounts are `gopay.Money`: an `int64` in the smallest unit of a currency, so
that no float rounds them. `gopay.Tomans(n)` and `gopay.Rials(n)` make the
amounts of Iran; a gateway that takes tomans fails with `ErrInvalidAmount` for
an amount that is not a whole number of tomans, rather than rounding it.

```go
gopay.Tomans(25_000)                         // 250,000 rials
gopay.Money{Value: 1050, Currency: gopay.USD} // 10.50 dollars
m, err := gopay.ParseMoney("10.50", gopay.EUR) // 1050 cents
```

### Options

What only some gateway takes is an option of the invoice, a type of the
gateway's package, such as the shares of a payment:

```go
gopay.Invoice{
	Amount: gopay.Tomans(100_000),
	Options: []gopay.Option{zarinpal.Wages{
		{IBAN: "IR000000000000000000000000", Amount: gopay.Tomans(10_000), Description: "the commission"},
	}},
}
```

A gateway fails with `ErrUnsupportedOption` for an option of another gateway.

### Errors

Every error of a gateway is a `*gopay.Error`, with the code and the message of
the gateway:

```go
var e *gopay.Error
if errors.As(err, &e) {
	log.Printf("%s %s failed: code %s: %s", e.Gateway, e.Op, e.Code, e.Message)
}
```

It wraps one of the errors of the package when one tells what happened:
`ErrAlreadyVerified`, `ErrPending`, `ErrNotPaid`, `ErrMismatch`,
`ErrInvalidAmount`, `ErrUnsupportedOption` and `ErrMissingData`.

### Development

The `local` gateway serves its own payment page, where you pay or cancel
without a real gateway:

```go
g, err := local.New(local.Config{
	PageURL:     "/gopay/local",
	CallbackURL: "https://shop.example/payments/callback",
})
mux.Handle("/gopay/local", g)
```

## Gateways

| Package | Gateway | Also | Options |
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
| `digipay` | [Digipay](https://mydigipay.com): card, wallet, installments | Deliver, Refund, RefundPartially | `TicketType`, `Agent`, `PreferredGateway`, `Basket`, `Splits` |
| `etebarino` | [Etebarino](https://etebarino.com), on credit | | `Items` |
| `fanavacard` | [Fanava Card](https://fanavacard.ir) | Refund | |
| `gooyapay` | [Gooyapay](https://gooyapay.ir) | | |
| `irandargah` | [IranDargah](https://irandargah.com) | | |
| `irankish` | [Irankish](https://irankish.com) | | |
| `jibit` | [Jibit](https://jibit.ir) | | `Wage`, `CheckPayerMobile` |
| `local` | for development and tests | | `Fail` |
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

Each package is `github.com/shetabit/gopay/gateway/<package>`, with its
`Config` and `New`; its documentation tells what its callback sends and what
its config needs.

## Coming from multipay

| multipay | gopay |
|---|---|
| the config of a driver in `config/payment.php` | the `Config` of its package, given to `New` |
| the drivers of `config/payment.php` | `gopay.NewDirector(gateways...)` |
| `Payment::via('zarinpal')->purchase($invoice, $callback)` | `director.Via("zarinpal").Purchase(ctx, inv)`, or `g.Purchase(ctx, inv)` with one gateway |
| `->pay()->render()` | `checkout.Redirect.ServeHTTP(w, r)`, or the redirect as JSON |
| `Payment::amount($amount)->transactionId($id)->verify()` | `director.Via(tx.Gateway).Verify(ctx, tx, params)`, or `g.Verify(ctx, tx, params)`, with the transaction of the purchase |
| `$invoice->detail('mobile', ...)` and the like | `Invoice.Payer`, `Invoice.Items`, and the options of the gateway |
| amounts in tomans or rials, as the config says | `gopay.Money`, whose currency says it |
| `InvalidPaymentException` | a `*gopay.Error` that wraps `ErrNotPaid`, `ErrMismatch`, ... |
| `PreviouslyVerifiedException` | `ErrAlreadyVerified`, along with the receipt |
| `TimeoutException` | `ErrPending` |
| `Payment::supports(Feature::REFUND)` | `director.Via(name).Supports(gopay.OpRefund)`, or `g.(gopay.Refunder)` |
| `FeatureNotSupportedException` | `errors.ErrUnsupported` |
| `DriverNotFoundException` | `ErrUnknownGateway` |

Verify checks what the callback says against the transaction it is given: the
id, the order and the amount, where the gateway tells them. A callback of
another payment fails with `ErrMismatch`, rather than verifying the payment it
names.

## License

MIT: see [LICENSE](LICENSE).
