package gopay

import (
	"fmt"
	"strconv"
	"strings"
)

// Currency is the ISO 4217 code of a currency, such as IRR or USD.
type Currency string

// Currencies the gateways of this module take.
const (
	IRR Currency = "IRR" // Iranian rial; a toman is ten rials
	USD Currency = "USD" // United States dollar
	EUR Currency = "EUR" // euro
	GBP Currency = "GBP" // pound sterling

	// XNO is nano, in millionths: its smallest unit, the raw, is 10^-30 XNO,
	// which no int64 can count.
	XNO Currency = "XNO"
)

// exponents has the currencies whose smallest unit is not a hundredth.
var exponents = map[Currency]int{
	IRR: 0, // no subunit of the rial is in use

	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0,
	"PYG": 0, "RWF": 0, "UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,

	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,

	XNO: 6,
}

// Exponent returns how many digits an amount of the currency has after the
// decimal point: 2 for USD, whose smallest unit is the cent, and 0 for IRR.
func (c Currency) Exponent() int {
	if e, ok := exponents[c]; ok {
		return e
	}
	return 2
}

// Money is an amount of money in the smallest unit of its currency: rials,
// cents and so on. Ten dollars and fifty cents are
//
//	gopay.Money{Value: 1050, Currency: gopay.USD}
//
// Money is comparable with ==.
type Money struct {
	Value    int64    `json:"value"`
	Currency Currency `json:"currency"`
}

// Rials returns the amount of n rials.
func Rials(n int64) Money {
	return Money{Value: n, Currency: IRR}
}

// Tomans returns the amount of n tomans, ten rials each.
func Tomans(n int64) Money {
	return Money{Value: n * 10, Currency: IRR}
}

// Rials returns the amount in rials. It fails with [ErrInvalidAmount] if the
// money is in another currency.
func (m Money) Rials() (int64, error) {
	if m.Currency != IRR {
		return 0, fmt.Errorf("%w: %v is not in rials", ErrInvalidAmount, m)
	}
	return m.Value, nil
}

// Tomans returns the amount in tomans. It fails with [ErrInvalidAmount] if the
// money is in another currency, or is not a whole number of tomans.
func (m Money) Tomans() (int64, error) {
	rials, err := m.Rials()
	if err != nil {
		return 0, err
	}
	if rials%10 != 0 {
		return 0, fmt.Errorf("%w: %v is not a whole number of tomans", ErrInvalidAmount, m)
	}
	return rials / 10, nil
}

// Decimal returns the amount in the main unit of its currency, as a decimal
// number: "10.50" for 1050 cents.
func (m Money) Decimal() string {
	digits := strconv.FormatInt(m.Value, 10)
	exponent := m.Currency.Exponent()
	if exponent == 0 {
		return digits
	}
	sign := ""
	if strings.HasPrefix(digits, "-") {
		sign, digits = "-", digits[1:]
	}
	if len(digits) <= exponent {
		digits = strings.Repeat("0", exponent-len(digits)+1) + digits
	}
	point := len(digits) - exponent
	return sign + digits[:point] + "." + digits[point:]
}

// String returns the amount and its currency, such as "10.50 USD".
func (m Money) String() string {
	return m.Decimal() + " " + string(m.Currency)
}

// ParseMoney reads a decimal amount in the main unit of the currency, such as
// "10.50" for ten dollars and fifty cents. It fails with [ErrInvalidAmount] if s
// is not a decimal number, or has more digits after the point than the
// currency has subunits for.
func ParseMoney(s string, c Currency) (Money, error) {
	invalid := fmt.Errorf("%w: %q is not an amount of %s", ErrInvalidAmount, s, c)
	digits, negative := strings.CutPrefix(s, "-")
	whole, fraction, hasPoint := strings.Cut(digits, ".")
	if !isDigits(whole) || hasPoint && !isDigits(fraction) {
		return Money{}, invalid
	}
	exponent := c.Exponent()
	if len(fraction) > exponent {
		if strings.Trim(fraction[exponent:], "0") != "" {
			return Money{}, invalid
		}
		fraction = fraction[:exponent]
	}
	fraction += strings.Repeat("0", exponent-len(fraction))
	value, err := strconv.ParseInt(whole+fraction, 10, 64)
	if err != nil {
		return Money{}, invalid
	}
	if negative {
		value = -value
	}
	return Money{Value: value, Currency: c}, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
