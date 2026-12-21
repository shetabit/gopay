// Package digipay is the gateway of Digipay, https://mydigipay.com, which
// takes payments by card, by wallet and in installments.
//
// A payment in installments, of the ticket types 5 and 13, is paid to the
// merchant once Deliver tells Digipay that its goods were delivered.
package digipay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "digipay"

// version is the version of the API of Digipay this package speaks.
const version = "2022-02-02"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL      string // empty means https://api.mydigipay.com
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	CallbackURL  string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient   *http.Client
}

// TicketType is the option of the ticket type of the payment, which tells
// how the payer can pay; the default 11 lets the payer choose.
type TicketType int

// Gateway returns the name of the gateway that takes the option.
func (TicketType) Gateway() string { return Name }

// Agent is the option of the agent of the payer, such as WEB, the default,
// ANDROID or IOS.
type Agent string

// Gateway returns the name of the gateway that takes the option.
func (Agent) Gateway() string { return Name }

// PreferredGateway is the option of the gateway that Digipay offers the
// payer first.
type PreferredGateway int

// Gateway returns the name of the gateway that takes the option.
func (PreferredGateway) Gateway() string { return Name }

// Basket is the option of the basket of the payment, in the JSON of the
// basketDetailsDto of Digipay.
type Basket json.RawMessage

// Gateway returns the name of the gateway that takes the option.
func (Basket) Gateway() string { return Name }

// MarshalJSON returns the basket.
func (b Basket) MarshalJSON() ([]byte, error) { return json.RawMessage(b).MarshalJSON() }

// Splits is the option of the shares of the payment, in the JSON of the
// splitDetailsList of Digipay.
type Splits json.RawMessage

// Gateway returns the name of the gateway that takes the option.
func (Splits) Gateway() string { return Name }

// MarshalJSON returns the shares.
func (s Splits) MarshalJSON() ([]byte, error) { return json.RawMessage(s).MarshalJSON() }

// Gateway is the gateway of Digipay. Its access token serves all of its
// payments.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
}

// New returns the gateway of Digipay.
func New(cfg Config) (*Gateway, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("digipay: the config needs a client id, a client secret, a username and a password")
	}
	cfg.BaseURL = cmp.Or(cfg.BaseURL, "https://api.mydigipay.com")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type ticketRequest struct {
	Amount           int64  `json:"amount"`
	CellNumber       string `json:"cellNumber"`
	ProviderID       string `json:"providerId"`
	CallbackURL      string `json:"callbackUrl"`
	PreferredGateway int    `json:"preferredGateway,omitempty"`
	BasketDetails    Basket `json:"basketDetailsDto,omitempty"`
	SplitDetails     Splits `json:"splitDetailsList,omitempty"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// payer needs a mobile number. The invoice takes the options TicketType,
// Agent, PreferredGateway, Basket and Splits.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	if inv.Payer.Mobile == "" {
		return nil, fmt.Errorf("%w: the payer has no mobile number, which the gateway needs", gopay.ErrMissingData)
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount, Kind: "11"}
	body := ticketRequest{Amount: rials, CellNumber: kit.Mobile(inv.Payer.Mobile), ProviderID: tx.OrderID, CallbackURL: callback}
	header := http.Header{"Agent": {"WEB"}, "Digipay-Version": {version}}
	for _, o := range inv.Options {
		switch o := o.(type) {
		case TicketType:
			tx.Kind = strconv.Itoa(int(o))
		case Agent:
			header.Set("Agent", string(o))
		case PreferredGateway:
			body.PreferredGateway = int(o)
		case Basket:
			body.BasketDetails = o
		case Splits:
			body.SplitDetails = o
		default:
			return nil, kit.UnsupportedOption(o)
		}
	}
	var a struct {
		Ticket      string `json:"ticket"`
		RedirectURL string `json:"redirectUrl"`
	}
	if _, err := g.call(ctx, "/digipay/api/tickets/business", tx.Kind, header, body, &a); err != nil {
		return nil, err
	}
	if a.Ticket == "" || a.RedirectURL == "" {
		return nil, errors.New("the answer of the gateway has no ticket or url")
	}
	tx.ID = a.Ticket
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: a.RedirectURL}}, nil
}

// Verify confirms the payment. The callback has the parameters type,
// trackingCode, providerId and amount. The receipt has the ticket type the
// payer paid with as its kind: keep its transaction for Deliver and the
// refunds.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "providerId", tx.OrderID); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	amount := strconv.FormatInt(rials, 10)
	if got := params.Get("amount"); got != "" && got != amount {
		return nil, &kit.Refusal{Message: "مبلغ تراکنش با مبلغ فاکتور مطابقت ندارد", Err: gopay.ErrMismatch}
	}
	trackingCode := params.Get("trackingCode")
	if trackingCode == "" {
		return nil, fmt.Errorf("%w: the callback has no trackingCode", gopay.ErrMissingData)
	}
	tx.Kind = cmp.Or(params.Get("type"), tx.Kind)
	var a struct {
		TrackingCode kit.Text `json:"trackingCode"`
		Amount       kit.Text `json:"amount"`
	}
	fields, err := g.call(ctx, "/digipay/api/purchases/verify", tx.Kind, nil,
		map[string]string{"trackingCode": trackingCode, "providerId": tx.OrderID}, &a)
	if err != nil {
		return nil, err
	}
	if a.Amount.String() != amount {
		return nil, &kit.Refusal{Message: "مبلغ تراکنش تاییدشده با مبلغ فاکتور مطابقت ندارد", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = cmp.Or(a.TrackingCode.String(), trackingCode)
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// Delivery is the delivery of the goods of a payment in installments.
type Delivery struct {
	InvoiceNumber string    // the number of the invoice of the goods; empty means the order id
	Date          time.Time // when the goods were delivered; zero means now
	Products      []string  // required: the names of the products delivered
}

// Deliver tells Digipay that the goods of the verified payment, which is in
// installments, were delivered, so that Digipay pays the merchant.
func (g *Gateway) Deliver(ctx context.Context, tx gopay.Transaction, d Delivery) (*gopay.Receipt, error) {
	receipt, err := g.deliver(ctx, tx, d)
	return receipt, kit.Wrap(Name, gopay.OpSettle, err)
}

func (g *Gateway) deliver(ctx context.Context, tx gopay.Transaction, d Delivery) (*gopay.Receipt, error) {
	if err := verified(tx); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"5", "13"}, tx.Kind) {
		return nil, fmt.Errorf("the payment of the ticket type %s is not in installments, so it needs no delivery", tx.Kind)
	}
	if len(d.Products) == 0 {
		return nil, fmt.Errorf("%w: the delivery has no products", gopay.ErrMissingData)
	}
	if d.Date.IsZero() {
		d.Date = time.Now()
	}
	return g.followUp(ctx, tx, "/digipay/api/purchases/deliver", map[string]any{
		"invoiceNumber": cmp.Or(d.InvoiceNumber, tx.OrderID),
		"deliveryDate":  d.Date.UnixMilli(),
		"trackingCode":  tx.ReferenceID,
		"products":      d.Products,
	})
}

// Refund reverses the verified payment: Digipay gives the payer back its
// whole amount.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	if err := verified(tx); err != nil {
		return nil, err
	}
	return g.followUp(ctx, tx, "/digipay/api/reverse", map[string]any{"trackingCode": tx.ReferenceID, "providerId": tx.OrderID})
}

// RefundPartially gives the payer back a part of the amount of the verified
// payment. The details of the receipt have the id of the refund as
// providerId.
func (g *Gateway) RefundPartially(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	receipt, err := g.refundPartially(ctx, tx, amount)
	return receipt, kit.Wrap(Name, gopay.OpRefundPartially, err)
}

func (g *Gateway) refundPartially(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	if amount.Currency != tx.Amount.Currency || amount.Value <= 0 || amount.Value > tx.Amount.Value {
		return nil, fmt.Errorf("%w: a refund of %v of a payment of %v", gopay.ErrInvalidAmount, amount, tx.Amount)
	}
	rials, err := kit.Rials(amount)
	if err != nil {
		return nil, err
	}
	if err := verified(tx); err != nil {
		return nil, err
	}
	refundID := kit.RandomNumber(15)
	receipt, err := g.followUp(ctx, tx, "/digipay/api/refunds", map[string]any{
		"providerId": refundID, "amount": rials, "saleTrackingCode": tx.ReferenceID,
	})
	if err != nil {
		return nil, err
	}
	if receipt.Details == nil {
		receipt.Details = map[string]string{}
	}
	receipt.Details["providerId"] = cmp.Or(receipt.Details["providerId"], refundID)
	return receipt, nil
}

// verified fails with gopay.ErrMissingData unless the transaction is of a
// payment that Verify verified.
func verified(tx gopay.Transaction) error {
	if tx.ReferenceID == "" || tx.Kind == "" {
		return fmt.Errorf("%w: the transaction has no tracking code or ticket type; use the transaction of the receipt of Verify", gopay.ErrMissingData)
	}
	return nil
}

func (g *Gateway) followUp(ctx context.Context, tx gopay.Transaction, path string, body any) (*gopay.Receipt, error) {
	fields, err := g.call(ctx, path, tx.Kind, nil, body, nil)
	if err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// fetch logs in.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	for _, field := range [][2]string{{"username", g.cfg.Username}, {"password", g.cfg.Password}, {"grant_type", "password"}} {
		if err := w.WriteField(field[0], field[1]); err != nil {
			return "", 0, err
		}
	}
	if err := w.Close(); err != nil {
		return "", 0, err
	}
	auth := base64.StdEncoding.EncodeToString([]byte(g.cfg.ClientID + ":" + g.cfg.ClientSecret))
	resp, err := g.http.Do(ctx, http.MethodPost, g.cfg.BaseURL+"/digipay/api/oauth/token", http.Header{
		"Authorization": {"Basic " + auth}, "Content-Type": {w.FormDataContentType()}, "Accept": {"application/json"},
	}, form.Bytes())
	if err != nil {
		return "", 0, err
	}
	if resp.Status == http.StatusUnauthorized {
		return "", 0, &kit.Refusal{Code: "401", Message: "خطا نام کاربری یا رمز عبور شما اشتباه می‌باشد."}
	}
	var a struct {
		AccessToken string   `json:"access_token"`
		ExpiresIn   kit.Text `json:"expires_in"`
	}
	if !resp.OK() || resp.Decode(&a) != nil || a.AccessToken == "" {
		return "", 0, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: "خطا در هنگام احراز هویت."}
	}
	seconds, _ := strconv.Atoi(a.ExpiresIn.String())
	return a.AccessToken, time.Duration(seconds) * time.Second, nil
}

// call posts to the API with the access token and the ticket type, and
// fails with the refusal of the gateway unless it answers with success.
func (g *Gateway) call(ctx context.Context, path, kind string, header http.Header, body, v any) (map[string]any, error) {
	endpoint := g.cfg.BaseURL + path + "?" + url.Values{"type": {kind}}.Encode()
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		h := header.Clone()
		if h == nil {
			h = http.Header{}
		}
		h.Set("Authorization", "Bearer "+token)
		return g.http.JSON(ctx, http.MethodPost, endpoint, h, body)
	})
	if err != nil {
		return nil, err
	}
	var a struct {
		Result struct {
			Status  kit.Text `json:"status"`
			Message string   `json:"message"`
		} `json:"result"`
	}
	_ = resp.Decode(&a) // the gateway may answer with an error page
	if !resp.OK() || a.Result.Status != "" && a.Result.Status != "0" {
		code := cmp.Or(a.Result.Status.String(), strconv.Itoa(resp.Status))
		return nil, &kit.Refusal{Code: code, Message: cmp.Or(a.Result.Message, "درخواست به دیجی‌پی انجام نشد.")}
	}
	var fields map[string]any
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	if v != nil {
		if err := resp.Decode(v); err != nil {
			return nil, err
		}
	}
	return fields, nil
}
