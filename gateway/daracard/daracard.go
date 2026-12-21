// Package daracard is the gateway of Daracard, https://daracard.co.
package daracard

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/des"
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
)

// Name is the name of the gateway.
const Name = "daracard"

const (
	requestURL = "https://ipg.daracard.co/api/v0/Request/PaymentRequest/"
	verifyURL  = "https://ipg.daracard.co/api/v0/Advice/Verify/"
	payURL     = "https://ipg.daracard.co/#/purchase/"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required: the merchant id, a base64 triple DES key that signs the requests
	TerminalID  string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using daracard"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Daracard.
type Gateway struct {
	cfg   Config
	block cipher.Block // the merchant id as a triple DES key, which signs the requests
	http  httpx.Client
	now   func() time.Time
}

// New returns the gateway of Daracard.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.TerminalID == "" {
		return nil, errors.New("daracard: the config needs a merchant id and a terminal id")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.MerchantID)
	if err != nil {
		return nil, fmt.Errorf("daracard: the merchant id is not base64: %w", err)
	}
	block, err := des.NewTripleDESCipher(key)
	if err != nil {
		return nil, fmt.Errorf("daracard: the merchant id is no triple DES key: %w", err)
	}
	if cfg.Description == "" {
		cfg.Description = "payment using daracard"
	}
	return &Gateway{cfg: cfg, block: block, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// sign encrypts text with the key in triple DES, in ECB mode with PKCS#7
// padding, and returns it in base64.
func (g *Gateway) sign(text string) string {
	size := g.block.BlockSize()
	padding := size - len(text)%size
	data := append([]byte(text), bytes.Repeat([]byte{byte(padding)}, padding)...)
	for i := 0; i < len(data); i += size {
		g.block.Encrypt(data[i:i+size], data[i:i+size])
	}
	return base64.StdEncoding.EncodeToString(data)
}

type purchaseRequest struct {
	TerminalID    string `json:"TerminalId"`
	MerchantID    string `json:"MerchantId"`
	Description   string `json:"description"`
	Amount        int64  `json:"Amount"`
	OrderID       string `json:"OrderId"`
	LocalDateTime string `json:"LocalDateTime"`
	SignData      string `json:"SignData"`
	ReturnURL     string `json:"ReturnUrl"`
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
	amount := strconv.FormatInt(rials, 10)
	// Like multipay, the signature is in base64 twice.
	signature := g.sign(g.cfg.TerminalID + ";" + tx.OrderID + ";" + amount)
	resp, err := g.http.JSON(ctx, http.MethodPost, requestURL, nil, purchaseRequest{
		TerminalID:    g.cfg.TerminalID,
		MerchantID:    g.cfg.MerchantID,
		Description:   kit.Description(inv, g.cfg.Description),
		Amount:        rials,
		OrderID:       tx.OrderID,
		LocalDateTime: g.now().In(kit.Tehran).Format(time.DateTime),
		SignData:      base64.StdEncoding.EncodeToString([]byte(signature)),
		ReturnURL:     callback,
	})
	if err != nil {
		return nil, err
	}
	if !resp.OK() {
		return nil, &kit.Refusal{Message: resp.Text()}
	}
	var a struct {
		ResultData struct {
			PurchaseToken string `json:"PurchaseToken"`
		} `json:"ResultData"`
	}
	if json.Unmarshal(resp.Body, &a) == nil {
		tx.ID = a.ResultData.PurchaseToken
	}
	if tx.ID == "" {
		return nil, resp.Unexpected(errors.New("no purchase token"))
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL, Fields: map[string]string{"token": tx.ID}},
	}, nil
}

// Verify confirms the payment. The callback has the parameter Token.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "Token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, verifyURL, nil, map[string]string{"Token": tx.ID})
	if err != nil {
		return nil, err
	}
	var (
		a struct {
			ResultCode    kit.Text `json:"resultCode"`
			ResultMessage string   `json:"resultMessage"`
			IssuerRRN     kit.Text `json:"IssuerRRN"`
			AcquirerRRN   kit.Text `json:"AcquirerRRN"`
		}
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.ResultCode != "0" {
		message := a.ResultMessage
		if message == "" {
			message = "خطای ناشناخته ای رخ داده است."
		}
		return nil, &kit.Refusal{Code: a.ResultCode.String(), Message: message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	tx.ReferenceID = a.IssuerRRN.String()
	if tx.ReferenceID == "" {
		tx.ReferenceID = a.AcquirerRRN.String()
	}
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}
