// Package gopay takes payments through the gateways of Iran and of the world
// with one API: the Go counterpart of shetabit/multipay.
//
// A payment takes two steps. [Gateway.Purchase] registers the invoice with
// the gateway, and gives the transaction to keep with the order and the
// redirect that sends the payer to pay. Once the gateway sends the payer
// back to the callback URL, [Gateway.Verify] confirms the payment with the
// parameters of that request, which [CallbackParams] reads, and gives its
// receipt.
//
// Each gateway is a package of the gateway directory, such as
// github.com/shetabit/gopay/gateway/zarinpal, with its own Config and New.
// A gateway keeps no state between payments, and is safe for concurrent
// use. Some do more than the two steps: assert the interfaces [Inquirer],
// [EligibilityChecker], [Settler], [Canceler], [Refunder], [PartialRefunder]
// and [Updater] to tell.
//
// A [Director] holds several gateways by their names, as the Payment of
// multipay holds its drivers. [Director.Via] chooses one by its name, and
// gives a [Driver] with every operation, so that the gateway can be switched
// by its name alone.
//
// Amounts are [Money]: an int64 in the smallest unit of a currency, so that
// no float rounds them. A toman is ten rials: [Tomans] and [Rials] make the
// amounts of Iran.
//
// Every error of a gateway is an [*Error], with the code and the message of
// the gateway. It wraps one of the errors of this package when one tells
// what happened, such as [ErrNotPaid] for a payment the payer canceled, or
// [ErrAlreadyVerified] for a callback the payer reloaded.
package gopay
