package kit_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/kit"
)

func TestOrderIDKeepsTheIDOfTheInvoice(t *testing.T) {
	if got := kit.OrderID(gopay.Invoice{OrderID: "order-42"}); got != "order-42" {
		t.Errorf("OrderID = %q, want order-42", got)
	}
}

func TestOrderIDMakesARandomNumberForInvoicesWithoutOne(t *testing.T) {
	first, second := kit.OrderID(gopay.Invoice{}), kit.OrderID(gopay.Invoice{})

	for _, id := range []string{first, second} {
		if !regexp.MustCompile(`^[1-9][0-9]{14}$`).MatchString(id) {
			t.Errorf("OrderID = %q, want a number of 15 digits", id)
		}
	}
	if first == second {
		t.Errorf("OrderID made %q twice", first)
	}
}

func TestNumericID(t *testing.T) {
	tests := []struct {
		id   string
		want int64
	}{
		{"42", 42},
		{"123456789012345678", 123456789012345678},
		// The others get the number multipay derives from them.
		{"abc", 182156265856254},
		{"1f0e9d2c-0b8a-4c63-9e71-5d4c3b2a1908", 665037565355532},
		{"0123", 588714226636704},
	}
	for _, tt := range tests {
		if got := kit.NumericID(tt.id); got != tt.want {
			t.Errorf("NumericID(%q) = %d, want %d", tt.id, got, tt.want)
		}
	}
}

func TestCallbackURL(t *testing.T) {
	got, err := kit.CallbackURL(gopay.Invoice{CallbackURL: "https://shop.test/order/42"}, "https://shop.test/back")
	if err != nil || got != "https://shop.test/order/42" {
		t.Errorf("CallbackURL of the invoice = %q, %v", got, err)
	}

	got, err = kit.CallbackURL(gopay.Invoice{}, "https://shop.test/back")
	if err != nil || got != "https://shop.test/back" {
		t.Errorf("CallbackURL of the config = %q, %v", got, err)
	}

	if _, err := kit.CallbackURL(gopay.Invoice{}, ""); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("CallbackURL without one: error %v, want ErrMissingData", err)
	}
}

func TestDescription(t *testing.T) {
	if got := kit.Description(gopay.Invoice{Description: "order 42"}, "a payment"); got != "order 42" {
		t.Errorf("Description = %q, want the invoice's", got)
	}
	if got := kit.Description(gopay.Invoice{}, "a payment"); got != "a payment" {
		t.Errorf("Description = %q, want the fallback", got)
	}
}

type option struct{ gateway string }

func (o option) Gateway() string { return o.gateway }

func TestNoOptions(t *testing.T) {
	if err := kit.NoOptions(gopay.Invoice{}); err != nil {
		t.Errorf("NoOptions of an invoice without options: %v", err)
	}
	err := kit.NoOptions(gopay.Invoice{Options: []gopay.Option{option{"zarinpal"}}})
	if !errors.Is(err, gopay.ErrUnsupportedOption) {
		t.Errorf("NoOptions: error %v, want ErrUnsupportedOption", err)
	}
}

func TestUnsupportedOptionNamesTheOption(t *testing.T) {
	err := kit.UnsupportedOption(option{"zarinpal"})

	if !errors.Is(err, gopay.ErrUnsupportedOption) {
		t.Errorf("error %v, want ErrUnsupportedOption", err)
	}
	if got, want := err.Error(), "gopay: unsupported invoice option: kit_test.option of zarinpal"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestWrap(t *testing.T) {
	if err := kit.Wrap("sep", gopay.OpVerify, nil); err != nil {
		t.Errorf("Wrap(nil) = %v, want nil", err)
	}

	cause := errors.New("connection reset")
	var gatewayErr *gopay.Error
	if !errors.As(kit.Wrap("sep", gopay.OpVerify, cause), &gatewayErr) ||
		*gatewayErr != (gopay.Error{Gateway: "sep", Op: gopay.OpVerify, Err: cause}) {
		t.Errorf("Wrap of a plain error = %#v", gatewayErr)
	}

	refusal := &kit.Refusal{Code: "-1", Message: "رد شد", Err: gopay.ErrNotPaid}
	if !errors.As(kit.Wrap("sep", gopay.OpVerify, refusal), &gatewayErr) ||
		*gatewayErr != (gopay.Error{
			Gateway: "sep", Op: gopay.OpVerify, Code: "-1", Message: "رد شد", Err: gopay.ErrNotPaid,
		}) {
		t.Errorf("Wrap of a refusal = %#v", gatewayErr)
	}

	already := &gopay.Error{Gateway: "sep", Op: gopay.OpInquire}
	if err := kit.Wrap("sep", gopay.OpVerify, already); err != already {
		t.Errorf("Wrap of a gateway error = %v, want it unchanged", err)
	}
}

func TestRefusalIsAnError(t *testing.T) {
	refusal := &kit.Refusal{Code: "-1", Message: "رد شد", Err: gopay.ErrNotPaid}

	if got, want := refusal.Error(), "رد شد (code -1): gopay: payment not paid"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if !errors.Is(refusal, gopay.ErrNotPaid) {
		t.Error("the refusal does not unwrap its cause")
	}
}

func TestDetails(t *testing.T) {
	var answer map[string]any
	data := `{"code":100,"fee":1250.5,"card_pan":"5022****1234","wages":null,"ok":true,"meta":{"a":[1]}}`
	if err := json.Unmarshal([]byte(data), &answer); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"code": "100", "fee": "1250.5", "card_pan": "5022****1234", "ok": "true", "meta": `{"a":[1]}`,
	}
	if got := kit.Details(answer); !reflect.DeepEqual(got, want) {
		t.Errorf("Details = %v, want %v", got, want)
	}
	if got := kit.Details(nil); got != nil {
		t.Errorf("Details(nil) = %v, want nil", got)
	}
}

func TestParams(t *testing.T) {
	params := url.Values{"RefNum": {"R1"}, "State": {"OK"}, "Empty": {""}}

	want := map[string]string{"RefNum": "R1", "State": "OK"}
	if got := kit.Params(params, "RefNum", "State", "Empty", "Missing"); !reflect.DeepEqual(got, want) {
		t.Errorf("Params = %v, want %v", got, want)
	}
}

func TestMobile(t *testing.T) {
	tests := []struct {
		in, national, international string
	}{
		{"09121234567", "09121234567", "989121234567"},
		{"9121234567", "09121234567", "989121234567"},
		{"989121234567", "09121234567", "989121234567"},
		{"+98 912 123 4567", "09121234567", "989121234567"},
		{"00989121234567", "09121234567", "989121234567"},
		{"۰۹۱۲۱۲۳۴۵۶۷", "09121234567", "989121234567"},
		{"٠٩١٢١٢٣٤٥٦٧", "09121234567", "989121234567"},
		{"", "", ""},
		{"021-12345678", "021-12345678", "021-12345678"},
	}
	for _, tt := range tests {
		if got := kit.Mobile(tt.in); got != tt.national {
			t.Errorf("Mobile(%q) = %q, want %q", tt.in, got, tt.national)
		}
		if got := kit.InternationalMobile(tt.in); got != tt.international {
			t.Errorf("InternationalMobile(%q) = %q, want %q", tt.in, got, tt.international)
		}
	}
}

func TestTextReadsAnyJSONScalar(t *testing.T) {
	var answer struct {
		Code    kit.Text `json:"code"`
		Status  kit.Text `json:"status"`
		Paid    kit.Text `json:"paid"`
		Fee     kit.Text `json:"fee"`
		Nothing kit.Text `json:"nothing"`
		Data    kit.Text `json:"data"`
	}
	data := `{"code":100,"status":"OK","paid":true,"fee":12.50,"nothing":null,"data":{"a": 1}}`
	if err := json.Unmarshal([]byte(data), &answer); err != nil {
		t.Fatal(err)
	}

	got := []kit.Text{answer.Code, answer.Status, answer.Paid, answer.Fee, answer.Nothing, answer.Data}
	want := []kit.Text{"100", "OK", "true", "12.50", "", `{"a":1}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Text values = %q, want %q", got, want)
	}
}

func TestAmountChecks(t *testing.T) {
	if got, err := kit.Rials(gopay.Tomans(10)); err != nil || got != 100 {
		t.Errorf("Rials(10 tomans) = %d, %v", got, err)
	}
	if got, err := kit.Tomans(gopay.Rials(100)); err != nil || got != 10 {
		t.Errorf("Tomans(100 rials) = %d, %v", got, err)
	}
	for _, m := range []gopay.Money{gopay.Rials(0), gopay.Rials(-10), {Value: 100, Currency: gopay.USD}} {
		if _, err := kit.Rials(m); !errors.Is(err, gopay.ErrInvalidAmount) {
			t.Errorf("Rials(%v): error %v, want ErrInvalidAmount", m, err)
		}
		if _, err := kit.Tomans(m); !errors.Is(err, gopay.ErrInvalidAmount) {
			t.Errorf("Tomans(%v): error %v, want ErrInvalidAmount", m, err)
		}
	}
	if _, err := kit.Tomans(gopay.Rials(15)); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("Tomans(15 rials): error %v, want ErrInvalidAmount", err)
	}
	if err := kit.Positive(gopay.Money{Value: 1, Currency: gopay.USD}); err != nil {
		t.Errorf("Positive(1 cent) = %v", err)
	}
	if err := kit.Positive(gopay.Money{Currency: gopay.USD}); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("Positive(0) = %v, want ErrInvalidAmount", err)
	}
}

func TestRandomNumber(t *testing.T) {
	for range 50 {
		if got := kit.RandomNumber(7); !regexp.MustCompile(`^[1-9][0-9]{6}$`).MatchString(got) {
			t.Fatalf("RandomNumber(7) = %q", got)
		}
	}
}

func TestCard(t *testing.T) {
	for _, cards := range [][]string{nil, {"6037991234567890"}} {
		got, err := kit.Card(gopay.Invoice{Payer: gopay.Payer{Cards: cards}})
		if err != nil || len(cards) == 1 && got != cards[0] || len(cards) == 0 && got != "" {
			t.Errorf("Card of %v = %q, %v", cards, got, err)
		}
	}
	_, err := kit.Card(gopay.Invoice{Payer: gopay.Payer{Cards: []string{"6037991234567890", "6104331234567890"}}})
	if !errors.Is(err, gopay.ErrUnsupportedOption) {
		t.Errorf("Card of two cards: error %v, want ErrUnsupportedOption", err)
	}
}

func TestSameID(t *testing.T) {
	params := url.Values{"token": {"T1"}}
	if err := kit.SameID(params, "token", "T1"); err != nil {
		t.Errorf("SameID of the same id: %v", err)
	}
	if err := kit.SameID(params, "authority", "T2"); err != nil {
		t.Errorf("SameID of a callback without the id: %v", err)
	}
	if err := kit.SameID(params, "token", "T2"); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("SameID of another id: error %v, want ErrMismatch", err)
	}
}

func TestRequireID(t *testing.T) {
	if err := kit.RequireID(gopay.Transaction{ID: "T1"}); err != nil {
		t.Errorf("RequireID of a transaction with an id: %v", err)
	}
	if err := kit.RequireID(gopay.Transaction{}); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("RequireID of a transaction without an id: %v, want ErrMissingData", err)
	}
}

func TestTehranHasNoDaylightSavingTime(t *testing.T) {
	for _, month := range []time.Month{time.January, time.July} {
		if _, offset := time.Date(2026, month, 1, 0, 0, 0, 0, kit.Tehran).Zone(); offset != 3*3600+1800 {
			t.Errorf("offset in %s = %d, want 3:30", month, offset)
		}
	}
}

func TestMessages(t *testing.T) {
	tests := map[string]string{
		`"token is not valid"`:                        "token is not valid",
		`["amount is too low","api key is wrong"]`:    "amount is too low, api key is wrong",
		`{"mobile":["is wrong"],"amount":["is low"]}`: "is low, is wrong",
		`{"message":"no access"}`:                     "no access",
		`[{"code":-11}]`:                              "",
		`null`:                                        "",
		``:                                            "",
	}
	for raw, want := range tests {
		if got := kit.Messages(json.RawMessage(raw)); got != want {
			t.Errorf("Messages(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestItems(t *testing.T) {
	usd := func(v int64) gopay.Money { return gopay.Money{Value: v, Currency: gopay.USD} }
	inv := gopay.Invoice{Amount: usd(2550), Items: []gopay.Item{
		{Name: "a book", Quantity: 2, Price: usd(1000)},
		{Name: "a pen", Price: usd(550)},
	}}

	items, err := kit.Items(inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Quantity != 2 || items[1].Quantity != 1 {
		t.Errorf("Items = %+v, want the quantity 1 for the item without one", items)
	}
	if items, err := kit.Items(gopay.Invoice{Amount: usd(2550)}); items != nil || err != nil {
		t.Errorf("Items of an invoice without items = %v, %v", items, err)
	}
	for _, bad := range [][]gopay.Item{
		{{Name: "a book", Price: usd(1000)}},
		{{Name: "a book", Price: gopay.Money{Value: 2550, Currency: gopay.EUR}}},
		{{Name: "a book", Quantity: -1, Price: usd(-2550)}},
	} {
		if _, err := kit.Items(gopay.Invoice{Amount: usd(2550), Items: bad}); !errors.Is(err, gopay.ErrInvalidAmount) {
			t.Errorf("Items of %+v: error %v, want ErrInvalidAmount", bad, err)
		}
	}
}

func TestDecodeKeepsTheNumbers(t *testing.T) {
	var fields map[string]any
	if err := kit.Decode([]byte(`{"id":12345678901234567890,"amount":10.5}`), &fields); err != nil {
		t.Fatal(err)
	}

	if got := kit.Details(fields); got["id"] != "12345678901234567890" || got["amount"] != "10.5" {
		t.Errorf("details = %v", got)
	}
	if err := kit.Decode([]byte(`{`), &fields); err == nil {
		t.Error("Decode of bad JSON: no error")
	}
}
