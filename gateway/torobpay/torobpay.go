// Package torobpay is the gateway of Torob Pay, https://torobpay.com, which
// sells on credit.
//
// A payment is verified once the payer pays, and the merchant then settles
// it, cancels it, or changes its cart, such as when an item cannot be
// delivered. Torob Pay pays the merchant for settled payments only.
package torobpay

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "torobpay"

// methodType is the payment method of Torob Pay.
const methodType = "ONLINE_CREDIT"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL      string // empty means https://cpg.torobpay.com
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	CallbackURL  string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient   *http.Client
}

// Cart is the option of what a payment is of, beyond the items of its
// invoice. The amount of the invoice is what the payer pays through Torob
// Pay: the total of the cart less the discount and the external source.
type Cart struct {
	Shipping         gopay.Money
	Tax              gopay.Money
	ShippingIncluded bool // whether the prices of the items include the shipment
	TaxIncluded      bool // whether the prices of the items include the tax
	Discount         gopay.Money
	ExternalSource   gopay.Money    // the part the payer pays from another source, such as a wallet
	Commissions      map[string]int // the commission types of Torob Pay for the items, by their ids
}

// Gateway returns the name of the gateway that takes the option.
func (Cart) Gateway() string { return Name }

// Customer is the option of where the payer lives, which Torob Pay takes
// for its credit.
type Customer struct {
	Address           string
	PostalCode        string
	City              string
	Province          string
	RegistrationPhone string // the phone number the payer has with the merchant
}

// Gateway returns the name of the gateway that takes the option.
func (Customer) Gateway() string { return Name }

// Gateway is the gateway of Torob Pay. Its access token serves all of its
// payments.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
}

// New returns the gateway of Torob Pay.
func New(cfg Config) (*Gateway, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("torobpay: the config needs a client id, a client secret, a username and a password")
	}
	cfg.BaseURL = cmp.Or(cfg.BaseURL, "https://cpg.torobpay.com")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// fetch logs in.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	auth := base64.StdEncoding.EncodeToString([]byte(g.cfg.ClientID + ":" + g.cfg.ClientSecret))
	resp, err := g.http.Form(ctx, http.MethodPost, g.cfg.BaseURL+"/api/online/v1/oauth/token",
		http.Header{"Authorization": {"Basic " + auth}, "Accept": {"application/json"}},
		url.Values{"grant_type": {"password"}, "scope": {"online-merchant"}, "username": {g.cfg.Username}, "password": {g.cfg.Password}})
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

type answer struct {
	Successful bool            `json:"successful"`
	Response   json.RawMessage `json:"response"`
	ErrorData  struct {
		ErrorCode kit.Text `json:"errorCode"`
		Message   string   `json:"message"`
	} `json:"errorData"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// call calls the API with the token, and returns the response of its answer
// as v, and as fields. It fails with the refusal of the gateway unless the
// answer is a success.
func (g *Gateway) call(ctx context.Context, method, path string, query url.Values, body, v any, failure string) (map[string]any, error) {
	endpoint := g.cfg.BaseURL + path
	if query != nil {
		endpoint += "?" + query.Encode()
	}
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		header := http.Header{"Authorization": {"Bearer " + token}, "Accept": {"application/json"}}
		if body == nil {
			return g.http.Do(ctx, method, endpoint, header, nil)
		}
		return g.http.JSON(ctx, method, endpoint, header, body)
	})
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	var fields map[string]any
	if !resp.OK() || !a.Successful || kit.Decode(a.Response, &fields) != nil || fields == nil {
		message := cmp.Or(a.Error.Message, a.ErrorData.Message, failure)
		return nil, &kit.Refusal{Code: cmp.Or(a.ErrorData.ErrorCode.String(), strconv.Itoa(resp.Status)), Message: message}
	}
	if v != nil {
		if err := json.Unmarshal(a.Response, v); err != nil {
			return nil, resp.Unexpected(err)
		}
	}
	return fields, nil
}

type cartItemJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Category       string `json:"category"`
	Count          int    `json:"count"`
	Amount         int64  `json:"amount"`
	CommissionType *int   `json:"commissionType,omitempty"`
}

type cartJSON struct {
	CartID             string         `json:"cartId"`
	TotalAmount        int64          `json:"totalAmount"`
	ShippingAmount     int64          `json:"shippingAmount"`
	TaxAmount          int64          `json:"taxAmount"`
	IsShipmentIncluded bool           `json:"isShipmentIncluded"`
	IsTaxIncluded      bool           `json:"isTaxIncluded"`
	CartItems          []cartItemJSON `json:"cartItems"`
}

// order returns the fields of the request of a payment of the invoice: its
// amount, its cart, its options and the name of the payer.
func (g *Gateway) order(inv gopay.Invoice, orderID string) (map[string]any, error) {
	if len(inv.Items) == 0 {
		return nil, fmt.Errorf("%w: the invoice has no items, which the gateway needs", gopay.ErrMissingData)
	}
	var c Cart
	fields := map[string]any{}
	for _, o := range inv.Options {
		switch o := o.(type) {
		case Cart:
			c = o
		case Customer:
			for name, value := range map[string]string{
				"address": o.Address, "postalCode": o.PostalCode, "city": o.City, "province": o.Province,
				"registration_phone_number": o.RegistrationPhone,
			} {
				if value != "" {
					fields[name] = value
				}
			}
		default:
			return nil, kit.UnsupportedOption(o)
		}
	}
	if inv.Payer.Name != "" {
		fields["customer_full_name"] = inv.Payer.Name
	}
	amounts := map[string]gopay.Money{"amount": inv.Amount, "shipping": c.Shipping, "tax": c.Tax, "discount": c.Discount, "external": c.ExternalSource}
	rials := map[string]int64{}
	for name, m := range amounts {
		if m == (gopay.Money{}) && name != "amount" {
			continue
		}
		r, err := kit.Rials(m)
		if err != nil {
			return nil, fmt.Errorf("the %s: %w", name, err)
		}
		rials[name] = r
	}
	items := make([]cartItemJSON, len(inv.Items))
	for i, it := range inv.Items {
		amount, err := kit.Rials(it.Price)
		if err != nil {
			return nil, fmt.Errorf("the item %q: %w", it.Name, err)
		}
		item := cartItemJSON{
			ID:       cmp.Or(it.ID, strconv.Itoa(i+1)),
			Name:     it.Name,
			Category: it.Category,
			Count:    max(it.Quantity, 1),
			Amount:   amount,
		}
		if commission, ok := c.Commissions[it.ID]; ok && it.ID != "" {
			item.CommissionType = &commission
		}
		items[i] = item
	}
	fields["amount"] = rials["amount"]
	fields["paymentMethodTypeDto"] = methodType
	if rials["discount"] > 0 {
		fields["discountAmount"] = rials["discount"]
	}
	if rials["external"] > 0 {
		fields["externalSourceAmount"] = rials["external"]
	}
	fields["cartList"] = []cartJSON{{
		CartID:             orderID,
		TotalAmount:        rials["amount"] + rials["discount"] + rials["external"],
		ShippingAmount:     rials["shipping"],
		TaxAmount:          rials["tax"],
		IsShipmentIncluded: c.ShippingIncluded,
		IsTaxIncluded:      c.TaxIncluded,
		CartItems:          items,
	}}
	return fields, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice needs items, and takes the options Cart and Customer.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	body, err := g.order(inv, tx.OrderID)
	if err != nil {
		return nil, err
	}
	body["transactionId"] = tx.OrderID
	body["returnURL"] = callback
	if inv.Payer.Mobile != "" {
		body["mobile"] = kit.Mobile(inv.Payer.Mobile)
	}
	var a struct {
		PaymentToken   string `json:"paymentToken"`
		PaymentPageURL string `json:"paymentPageUrl"`
	}
	if _, err := g.call(ctx, http.MethodPost, "/api/online/payment/v1/token", nil, body, &a,
		"خطا در هنگام درخواست برای پرداخت رخ داده است."); err != nil {
		return nil, err
	}
	if a.PaymentToken == "" || a.PaymentPageURL == "" {
		return nil, errors.New("the answer of the gateway has no payment token or page")
	}
	tx.ID = a.PaymentToken
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodGet, URL: a.PaymentPageURL, Fields: map[string]string{"payment_token": tx.ID},
	}}, nil
}

// Verify confirms the payment. The callback has the parameter state. If the
// gateway does not answer, Verify asks the status of the payment, and fails
// with gopay.ErrPending unless it is verified.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if state := params.Get("state"); state != "" && state != "OK" {
		return nil, &kit.Refusal{Code: state, Message: "پرداخت توسط کاربر انجام نشد یا ناموفق بود.", Err: gopay.ErrNotPaid}
	}
	receipt, err := g.followUp(ctx, tx, "verify", "تراکنش تایید نشد")
	var transport *url.Error
	if !errors.As(err, &transport) {
		return receipt, err
	}
	inquiry, inquiryErr := g.inquire(ctx, tx)
	if inquiryErr != nil || inquiry.Status != gopay.StatusVerified && inquiry.Status != gopay.StatusSettled {
		return nil, &kit.Refusal{Message: "پاسخی از درگاه دریافت نشد.", Err: errors.Join(gopay.ErrPending, err)}
	}
	tx.ReferenceID = inquiry.Details["transactionId"]
	return &gopay.Receipt{Transaction: tx, Details: inquiry.Details}, nil
}

// followUp makes an operation of the API on the payment, and returns its
// receipt.
func (g *Gateway) followUp(ctx context.Context, tx gopay.Transaction, operation, failure string) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var a struct {
		TransactionID kit.Text `json:"transactionId"`
	}
	fields, err := g.call(ctx, http.MethodPost, "/api/online/payment/v1/"+operation, nil,
		map[string]string{"paymentToken": tx.ID}, &a, failure)
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = cmp.Or(a.TransactionID.String(), tx.ReferenceID)
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

var statuses = map[string]gopay.Status{
	"PENDING": gopay.StatusPending,
	"VERIFY":  gopay.StatusVerified,
	"SETTLE":  gopay.StatusSettled,
	"REVERT":  gopay.StatusRefunded,
	"CANCEL":  gopay.StatusCanceled,
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var a struct {
		Status string `json:"status"`
	}
	fields, err := g.call(ctx, http.MethodGet, "/api/online/payment/v1/status", url.Values{"paymentToken": {tx.ID}}, nil, &a,
		"خطا در استعلام تراکنش")
	if err != nil {
		return nil, err
	}
	status, ok := statuses[a.Status]
	if !ok {
		status = gopay.StatusUnknown
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: kit.Details(fields)}, nil
}

// CheckEligibility tells whether Torob Pay gives the payer credit for the
// amount of the invoice.
func (g *Gateway) CheckEligibility(ctx context.Context, inv gopay.Invoice) (*gopay.Eligibility, error) {
	eligibility, err := g.checkEligibility(ctx, inv)
	return eligibility, kit.Wrap(Name, gopay.OpCheckEligibility, err)
}

func (g *Gateway) checkEligibility(ctx context.Context, inv gopay.Invoice) (*gopay.Eligibility, error) {
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	var a struct {
		Eligible     bool   `json:"eligible"`
		TitleMessage string `json:"titleMessage"`
		TitleSnake   string `json:"title_message"`
		Title        string `json:"title"`
		Description  string `json:"description"`
	}
	fields, err := g.call(ctx, http.MethodGet, "/api/online/offer/v1/eligible", url.Values{"amount": {strconv.FormatInt(rials, 10)}}, nil, &a,
		"خطا در هنگام بررسی صلاحیت درگاه رخ داده است.")
	if err != nil {
		return nil, err
	}
	return &gopay.Eligibility{
		Gateway:     Name,
		Eligible:    a.Eligible,
		Title:       cmp.Or(a.TitleMessage, a.TitleSnake, a.Title),
		Description: a.Description,
		Details:     kit.Details(fields),
	}, nil
}

// Settle settles the verified payment, so that Torob Pay pays the merchant.
func (g *Gateway) Settle(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.followUp(ctx, tx, "settle", "خطا در تایید نهایی تراکنش رخ داده است.")
	return receipt, kit.Wrap(Name, gopay.OpSettle, err)
}

// Cancel cancels the verified payment before it is settled.
func (g *Gateway) Cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.followUp(ctx, tx, "cancel", "خطا در لغو تراکنش")
	return receipt, kit.Wrap(Name, gopay.OpCancel, err)
}

// Refund reverts the settled payment, in whole.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.followUp(ctx, tx, "revert", "خطا در برگشت تراکنش")
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

// Update changes the amount and the cart of the verified payment to those of
// the invoice, before it is settled.
func (g *Gateway) Update(ctx context.Context, tx gopay.Transaction, inv gopay.Invoice) (*gopay.Receipt, error) {
	receipt, err := g.update(ctx, tx, inv)
	return receipt, kit.Wrap(Name, gopay.OpUpdate, err)
}

func (g *Gateway) update(ctx context.Context, tx gopay.Transaction, inv gopay.Invoice) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	body, err := g.order(inv, tx.OrderID)
	if err != nil {
		return nil, err
	}
	body["paymentToken"] = tx.ID
	var a struct {
		TransactionID kit.Text `json:"transactionId"`
	}
	fields, err := g.call(ctx, http.MethodPost, "/api/online/payment/v1/update", nil, body, &a, "خطا در بروزرسانی تراکنش رخ داده است.")
	if err != nil {
		return nil, err
	}
	tx.Amount = inv.Amount
	tx.ReferenceID = cmp.Or(a.TransactionID.String(), tx.ReferenceID)
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}
