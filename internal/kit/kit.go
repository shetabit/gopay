// Package kit has what the gateways of this module share: invoice defaults,
// order ids, mobile numbers, details and failures.
package kit

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
)

// OrderID returns the order id of the invoice, or a random number of 15
// digits if it has none.
func OrderID(inv gopay.Invoice) string {
	if inv.OrderID != "" {
		return inv.OrderID
	}
	return RandomNumber(15)
}

// RandomNumber returns a random number of the digits given, up to 18.
func RandomNumber(digits int) string {
	low := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits-1)), nil)
	n, err := rand.Int(rand.Reader, new(big.Int).Mul(low, big.NewInt(9)))
	if err != nil {
		panic(err) // crypto/rand does not fail
	}
	return n.Add(n, low).String()
}

// Positive fails with gopay.ErrInvalidAmount for an amount that is not more
// than zero.
func Positive(m gopay.Money) error {
	if m.Value <= 0 {
		return fmt.Errorf("%w: %v is not more than zero", gopay.ErrInvalidAmount, m)
	}
	return nil
}

// Rials returns an amount of more than zero in rials.
func Rials(m gopay.Money) (int64, error) {
	if err := Positive(m); err != nil {
		return 0, err
	}
	return m.Rials()
}

// Tomans returns an amount of more than zero in tomans.
func Tomans(m gopay.Money) (int64, error) {
	if err := Positive(m); err != nil {
		return 0, err
	}
	return m.Tomans()
}

var plainNumber = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

// NumericID returns the order id as a number, for the gateways that take
// only numbers. An id that is not a number of up to 18 digits gets a number
// of 15 digits derived from it, the one multipay derives.
func NumericID(id string) int64 {
	if plainNumber.MatchString(id) {
		n, _ := strconv.ParseInt(id, 10, 64)
		return n
	}
	sum := sha256.Sum256([]byte(id))
	prefix, _ := strconv.ParseUint(hex.EncodeToString(sum[:])[:15], 16, 64)
	return 1e14 + int64(prefix%9e14)
}

// CallbackURL returns the callback URL of the invoice, or fallback if it has
// none. It fails with gopay.ErrMissingData if both are empty.
func CallbackURL(inv gopay.Invoice, fallback string) (string, error) {
	switch {
	case inv.CallbackURL != "":
		return inv.CallbackURL, nil
	case fallback != "":
		return fallback, nil
	}
	return "", fmt.Errorf("%w: no callback URL in the invoice or the config", gopay.ErrMissingData)
}

// Description returns the description of the invoice, or fallback if it has
// none.
func Description(inv gopay.Invoice, fallback string) string {
	if inv.Description != "" {
		return inv.Description
	}
	return fallback
}

// NoOptions fails with gopay.ErrUnsupportedOption if the invoice has options,
// for the gateways that take none.
func NoOptions(inv gopay.Invoice) error {
	if len(inv.Options) > 0 {
		return UnsupportedOption(inv.Options[0])
	}
	return nil
}

// UnsupportedOption returns the error of a gateway that does not take o.
func UnsupportedOption(o gopay.Option) error {
	return fmt.Errorf("%w: %T of %s", gopay.ErrUnsupportedOption, o, o.Gateway())
}

// Refusal is an answer of a gateway that refuses an operation.
type Refusal struct {
	Code    string // the gateway's code for the refusal
	Message string // the gateway's description of the refusal
	Err     error  // what the refusal means, such as gopay.ErrNotPaid
}

func (r *Refusal) Error() string {
	text := r.Message
	if r.Code != "" {
		text += " (code " + r.Code + ")"
	}
	if r.Err != nil {
		text += ": " + r.Err.Error()
	}
	return strings.TrimPrefix(text, " ")
}

// Unwrap returns what the refusal means.
func (r *Refusal) Unwrap() error {
	return r.Err
}

// Wrap returns err as the *gopay.Error of op of the gateway: a Refusal gives
// its code and message, any other error is the cause. It returns a
// *gopay.Error as it is, and nil for nil.
func Wrap(gateway string, op gopay.Op, err error) error {
	if err == nil {
		return nil
	}
	var gatewayErr *gopay.Error
	if errors.As(err, &gatewayErr) {
		return err
	}
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return &gopay.Error{Gateway: gateway, Op: op, Code: refusal.Code, Message: refusal.Message, Err: refusal.Err}
	}
	return &gopay.Error{Gateway: gateway, Op: op, Err: err}
}

// Details returns the fields of a JSON object as text, for the details of a
// receipt: strings as they are, other values as JSON. It leaves out nulls.
func Details(object map[string]any) map[string]string {
	if object == nil {
		return nil
	}
	details := make(map[string]string, len(object))
	for name, value := range object {
		switch value := value.(type) {
		case nil:
		case string:
			details[name] = value
		case json.Number:
			details[name] = value.String()
		case float64:
			details[name] = strconv.FormatFloat(value, 'f', -1, 64)
		case bool:
			details[name] = strconv.FormatBool(value)
		default:
			data, err := json.Marshal(value)
			if err == nil {
				details[name] = string(data)
			}
		}
	}
	return details
}

// Params returns the named parameters of a callback that are not empty, for
// the details of a receipt.
func Params(params url.Values, names ...string) map[string]string {
	details := make(map[string]string, len(names))
	for _, name := range names {
		if value := params.Get(name); value != "" {
			details[name] = value
		}
	}
	return details
}

var (
	iranMobile    = regexp.MustCompile(`^(?:\+98|0098|98|0)?(9[0-9]{9})$`)
	digitReplacer = strings.NewReplacer(
		"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4", "۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
		"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4", "٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
		" ", "", "-", "", "(", "", ")", "",
	)
)

// Mobile returns an Iranian mobile number in its national form, such as
// 09121234567, written with any digits and separators. It returns any other
// number as it is.
func Mobile(number string) string {
	if m := iranMobile.FindStringSubmatch(digitReplacer.Replace(number)); m != nil {
		return "0" + m[1]
	}
	return number
}

// InternationalMobile returns an Iranian mobile number in its international
// form without a plus, such as 989121234567. It returns any other number as
// it is.
func InternationalMobile(number string) string {
	if m := iranMobile.FindStringSubmatch(digitReplacer.Replace(number)); m != nil {
		return "98" + m[1]
	}
	return number
}

// Text is a JSON value read as text, for the gateways that send numbers as
// strings, or strings as numbers: a string as it is, null as empty, and any
// other value as JSON.
type Text string

// UnmarshalJSON reads any JSON value.
func (t *Text) UnmarshalJSON(data []byte) error {
	var s string
	switch {
	case json.Unmarshal(data, &s) == nil:
		*t = Text(s)
	case string(data) == "null":
		*t = ""
	default:
		var compact bytes.Buffer
		if err := json.Compact(&compact, data); err != nil {
			return err
		}
		*t = Text(compact.String())
	}
	return nil
}

// String returns the text.
func (t Text) String() string {
	return string(t)
}

// Card returns the card the payer must pay with, for the gateways that
// restrict a payment to one card: none if the payer has no cards.
func Card(inv gopay.Invoice) (string, error) {
	switch len(inv.Payer.Cards) {
	case 0:
		return "", nil
	case 1:
		return inv.Payer.Cards[0], nil
	}
	return "", fmt.Errorf("%w: the gateway restricts a payment to one card", gopay.ErrUnsupportedOption)
}

// SameID fails with gopay.ErrMismatch if the callback params have the
// parameter name with another value than id.
func SameID(params url.Values, name, id string) error {
	if got := params.Get(name); got != "" && got != id {
		return &Refusal{Message: "the callback is of another payment", Err: gopay.ErrMismatch}
	}
	return nil
}

// RequireID fails with gopay.ErrMissingData if the transaction has no id.
func RequireID(tx gopay.Transaction) error {
	if tx.ID == "" {
		return fmt.Errorf("%w: the transaction has no id", gopay.ErrMissingData)
	}
	return nil
}

// Tehran is the time zone of Iran, which has had no daylight saving time
// since 2022. It needs no time zone database.
var Tehran = time.FixedZone("Asia/Tehran", 3*3600+1800)

// Messages returns the text of the messages in raw, joined with commas: a
// string, or the strings in an array or in the values of an object, such as
// the errors of a validation.
func Messages(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	var messages []string
	var collect func(v any)
	collect = func(v any) {
		switch v := v.(type) {
		case string:
			if v != "" {
				messages = append(messages, v)
			}
		case []any:
			for _, item := range v {
				collect(item)
			}
		case map[string]any:
			keys := make([]string, 0, len(v))
			for key := range v {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				collect(v[key])
			}
		}
	}
	collect(value)
	return strings.Join(messages, ", ")
}

// Items returns the items of the invoice, with the quantity 1 for those
// without one. It fails with gopay.ErrInvalidAmount unless the items are in
// the currency of the invoice and add up to its amount.
func Items(inv gopay.Invoice) ([]gopay.Item, error) {
	if len(inv.Items) == 0 {
		return nil, nil
	}
	items := make([]gopay.Item, len(inv.Items))
	var total int64
	for i, item := range inv.Items {
		if item.Quantity == 0 {
			item.Quantity = 1
		}
		if item.Quantity < 0 || item.Price.Value <= 0 || item.Price.Currency != inv.Amount.Currency {
			return nil, fmt.Errorf("%w: the item %q", gopay.ErrInvalidAmount, item.Name)
		}
		total += item.Price.Value * int64(item.Quantity)
		items[i] = item
	}
	if total != inv.Amount.Value {
		return nil, fmt.Errorf("%w: the items add up to %d, not to the amount of the invoice", gopay.ErrInvalidAmount, total)
	}
	return items, nil
}

// Decode decodes the JSON data into v, with its numbers as json.Number, so
// that large ids keep all their digits.
func Decode(data []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d.Decode(v)
}
