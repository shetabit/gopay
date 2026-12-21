// Package gopay takes payments through the gateways of Iran and of the
// world, with one API.
//
// Make the driver of each gateway you use with the New of its package, such
// as github.com/shetabit/gopay/gateway/zarinpal, and give them all to a
// [Director]. Then make every payment via the director: [Director.Via]
// chooses a driver by its name, such as one of your config, so that a switch
// to another driver changes a name, not your code.
//
//	director, err := gopay.NewDirector(zarinpalDriver, sepDriver)
//	...
//	checkout, err := director.Via("zarinpal").Purchase(ctx, invoice)
//
// A payment takes two steps. [Driver.Purchase] registers the invoice with
// the gateway, and gives the transaction to keep with the order and the
// redirect that sends the payer to pay. Once the gateway sends the payer
// back to the callback URL, [Driver.Verify] confirms the payment with the
// parameters of that request, which [CallbackParams] reads, and gives its
// receipt. Verify via tx.Gateway, the name of the driver that took the
// payment, so that it still reaches that driver after a switch.
//
// Some drivers do more than the two steps, such as refunds: [Driver.Supports]
// tells which, and the others fail with [errors.ErrUnsupported].
//
// Amounts are [Money]: an int64 in the smallest unit of a currency, so that
// no float rounds them. A toman is ten rials: [Tomans] and [Rials] make the
// amounts of Iran.
//
// Every error is an [*Error], with the code and the message of the gateway.
// It wraps one of the errors of this package when one tells what happened,
// such as [ErrNotPaid] for a payment the payer canceled, or
// [ErrAlreadyVerified] for a callback the payer reloaded.
package gopay
