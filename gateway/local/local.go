// Package local is a gateway for development and tests: its payment page,
// which the Gateway serves itself, lets you pay or cancel without paying.
//
// Mount the Gateway at its page URL, next to your own handlers:
//
//	g, err := local.New(local.Config{
//		PageURL:     "/gopay/local",
//		CallbackURL: "https://shop.example/payments/callback",
//	})
//	...
//	mux.Handle("/gopay/local", g)
//
// Do not use it in production: anyone can pay with it.
package local

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "local"

// Config configures the local gateway. Only PageURL is required: empty texts
// are those of multipay, in Persian.
type Config struct {
	PageURL     string // where the Gateway is mounted to serve its payment page
	CallbackURL string // where the page sends the payer back to, unless the invoice has its own

	Title        string // the title of the page
	Description  string // the text under the title
	OrderLabel   string // the label of the order id
	AmountLabel  string // the label of the amount
	PayButton    string // the text of the button that pays
	CancelButton string // the text of the button that cancels the payment
}

// Gateway is the local gateway. It is an http.Handler that serves its
// payment page.
type Gateway struct {
	cfg Config
}

// Fail is an option that makes the purchase fail, with the message given.
type Fail string

// Gateway returns the name of the local gateway.
func (Fail) Gateway() string { return Name }

// New returns a local gateway.
func New(cfg Config) (*Gateway, error) {
	if cfg.PageURL == "" {
		return nil, errors.New("local: the config has no page URL")
	}
	defaults := []struct {
		text  *string
		value string
	}{
		{&cfg.Title, "درگاه پرداخت تست"},
		{&cfg.Description, "این درگاه *صرفا* برای تست صحت روند پرداخت و لغو پرداخت میباشد"},
		{&cfg.OrderLabel, "شماره سفارش"},
		{&cfg.AmountLabel, "مبلغ قابل پرداخت"},
		{&cfg.PayButton, "پرداخت موفق"},
		{&cfg.CancelButton, "پرداخت ناموفق"},
	}
	for _, d := range defaults {
		if *d.text == "" {
			*d.text = d.value
		}
	}
	return &Gateway{cfg: cfg}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Purchase sends the payer to the payment page. It takes the Fail option.
func (g *Gateway) Purchase(_ context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(inv gopay.Invoice) (*gopay.Checkout, error) {
	var failure *kit.Refusal
	for _, o := range inv.Options {
		f, ok := o.(Fail)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		failure = &kit.Refusal{Message: string(f)}
	}
	if err := kit.Positive(inv.Amount); err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	if failure != nil {
		return nil, failure
	}
	page, err := url.Parse(g.cfg.PageURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, ID: kit.RandomNumber(7), OrderID: kit.OrderID(inv), Amount: inv.Amount}
	query := page.Query()
	query.Set("transaction", tx.ID)
	query.Set("order", tx.OrderID)
	query.Set("amount", tx.Amount.String())
	query.Set("callback", callback)
	page.RawQuery = query.Encode()
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: page.String()},
	}, nil
}

// Verify confirms the payment if the payer paid it on the page.
func (g *Gateway) Verify(_ context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	id := params.Get("transactionId")
	switch cancel := params.Get("cancel"); {
	case id == "" || cancel != "" && cancel != "false" && cancel != "0":
		return nil, kit.Wrap(Name, gopay.OpVerify, &kit.Refusal{
			Code: "0", Message: "تراکنش توسط خریدار لغو شده است.", Err: gopay.ErrNotPaid,
		})
	case id != tx.ID:
		return nil, kit.Wrap(Name, gopay.OpVerify, &kit.Refusal{
			Message: "the payer paid another transaction", Err: gopay.ErrMismatch,
		})
	}
	tx.ReferenceID = id
	return &gopay.Receipt{
		Transaction: tx,
		Details:     map[string]string{"orderId": tx.OrderID, "referenceNo": id},
	}, nil
}

// ServeHTTP serves the payment page of a purchase.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	p := page{
		Config:      g.cfg,
		Transaction: query.Get("transaction"),
		Order:       query.Get("order"),
		Amount:      groupDigits(query.Get("amount")),
		Callback:    query.Get("callback"),
	}
	if p.Transaction == "" || p.Callback == "" {
		http.Error(w, "local: the page has no payment to show", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := pageTemplate.Execute(w, p); err != nil {
		http.Error(w, "local: the page could not be written", http.StatusInternalServerError)
	}
}

type page struct {
	Config
	Transaction, Order, Amount, Callback string
}

// groupDigits puts thousands separators into the whole part of an amount
// such as "1500000 IRR".
func groupDigits(amount string) string {
	number, currency, _ := strings.Cut(amount, " ")
	whole, fraction, hasPoint := strings.Cut(number, ".")
	var b strings.Builder
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(digit)
	}
	if hasPoint {
		b.WriteString("." + fraction)
	}
	if currency != "" {
		b.WriteString(" " + currency)
	}
	return b.String()
}

var pageTemplate = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
body { font-family: Tahoma, sans-serif; display: flex; flex-direction: column; align-items: center; }
h1, p { text-align: center; margin: 0.5em 0; }
p { color: darkgray; }
dl { display: grid; grid-template-columns: 1fr 1fr; min-width: 320px; background: #efefef; padding: 20px; border-radius: 20px; }
dd { color: slategray; margin: 0 0 1em; }
.buttons { display: flex; gap: 1em; }
button { padding: 10px 20px; border: 0; border-radius: 6px; color: #fff; cursor: pointer; }
.pay { background: green; }
.cancel { background: red; }
</style>
</head>
<body>
<h1>{{.Title}}</h1>
<p>{{.Description}}</p>
<dl>
<dt>{{.OrderLabel}}</dt>
<dd>{{.Order}}</dd>
<dt>{{.AmountLabel}}</dt>
<dd>{{.Amount}}</dd>
</dl>
<div class="buttons">
<form method="post" action="{{.Callback}}">
<input type="hidden" name="transactionId" value="{{.Transaction}}">
<button class="pay" type="submit">{{.PayButton}}</button>
</form>
<form method="post" action="{{.Callback}}">
<input type="hidden" name="transactionId" value="{{.Transaction}}">
<input type="hidden" name="cancel" value="true">
<button class="cancel" type="submit">{{.CancelButton}}</button>
</form>
</div>
</body>
</html>
`))
