// Package parspal is the gateway of ParsPal, https://parspal.com.
package parspal

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "parspal"

// Config configures the gateway.
type Config struct {
	APIKey      string // required, unless Sandbox is set
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one
	Sandbox     bool   // use the sandbox of the gateway, with its test api key if APIKey is empty
	HTTPClient  *http.Client
}

// Gateway is the gateway of ParsPal.
type Gateway struct {
	cfg    Config
	base   string
	header http.Header
	http   httpx.Client
}

// New returns the gateway of ParsPal.
func New(cfg Config) (*Gateway, error) {
	base := "https://api.parspal.com/v1/payment"
	if cfg.Sandbox {
		base = "https://sandbox.api.parspal.com/v1/payment"
		if cfg.APIKey == "" {
			cfg.APIKey = "00000000aaaabbbbcccc000000000000"
		}
	}
	if cfg.APIKey == "" {
		return nil, errors.New("parspal: the config has no api key")
	}
	return &Gateway{
		cfg:    cfg,
		base:   base,
		header: http.Header{"ApiKey": {cfg.APIKey}},
		http:   httpx.Client{HTTP: cfg.HTTPClient},
	}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type payer struct {
	Name   string `json:"name,omitempty"`
	Mobile string `json:"mobile,omitempty"`
	Email  string `json:"email,omitempty"`
}

type purchaseRequest struct {
	Amount      int64  `json:"amount"`
	ReturnURL   string `json:"return_url"`
	OrderID     string `json:"order_id"`
	Description string `json:"description,omitempty"`
	Payer       payer  `json:"payer"`
}

type answer struct {
	Status    string   `json:"status"`
	Message   string   `json:"message"`
	ErrorCode kit.Text `json:"error_code"`
	PaymentID kit.Text `json:"payment_id"`
	Link      string   `json:"link"`
}

func (a *answer) refusal() *kit.Refusal {
	return &kit.Refusal{Code: a.ErrorCode.String(), Message: a.Message}
}

// Purchase registers the payment and sends the payer to the gateway.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.base+"/request", g.header, purchaseRequest{
		Amount:      rials,
		ReturnURL:   callback,
		OrderID:     tx.OrderID,
		Description: kit.Description(inv, g.cfg.Description),
		Payer:       payer{Name: inv.Payer.Name, Mobile: kit.Mobile(inv.Payer.Mobile), Email: inv.Payer.Email},
	})
	if err != nil {
		return nil, err
	}
	var a answer
	switch err := resp.Decode(&a); {
	case err != nil:
		return nil, err
	case a.Status != "ACCEPTED":
		return nil, a.refusal()
	case a.PaymentID == "" || a.Link == "":
		return nil, resp.Unexpected(errors.New("no payment id or link"))
	}
	tx.ID = a.PaymentID.String()
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: a.Link}}, nil
}

type verifyRequest struct {
	Amount        int64  `json:"amount"`
	ReceiptNumber string `json:"receipt_number"`
}

// Verify confirms the payment. The callback has the parameters status and
// receipt_number, which the verification needs.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if status := params.Get("status"); status != "100" {
		message, ok := statuses[status]
		if !ok {
			message = "پرداخت ناموفق"
		}
		return nil, &kit.Refusal{Code: status, Message: message, Err: gopay.ErrNotPaid}
	}
	receiptNumber := params.Get("receipt_number")
	if receiptNumber == "" {
		return nil, fmt.Errorf("%w: the callback has no receipt_number", gopay.ErrMissingData)
	}
	if err := kit.SameID(params, "payment_id", tx.ID); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.base+"/verify", g.header,
		verifyRequest{Amount: rials, ReceiptNumber: receiptNumber})
	if err != nil {
		return nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Status != "SUCCESSFUL" {
		return nil, a.refusal()
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	tx.ReferenceID = receiptNumber
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

var statuses = map[string]string{
	"99": "انصراف کاربر از پرداخت",
	"88": "پرداخت ناموفق",
	"77": "لغو پرداخت توسط کاربر",
}
