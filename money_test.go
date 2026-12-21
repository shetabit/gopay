package gopay_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/shetabit/gopay"
)

func TestTomansAreTenRials(t *testing.T) {
	if got, want := gopay.Tomans(1500), gopay.Rials(15000); got != want {
		t.Errorf("Tomans(1500) = %v, want %v", got, want)
	}
	if got := gopay.Rials(15000).Currency; got != gopay.IRR {
		t.Errorf("Rials(15000).Currency = %q, want IRR", got)
	}
}

func TestMoneyInRials(t *testing.T) {
	got, err := gopay.Tomans(1500).Rials()
	if err != nil || got != 15000 {
		t.Errorf("Tomans(1500).Rials() = %d, %v, want 15000, nil", got, err)
	}

	_, err = gopay.Money{Value: 1500, Currency: gopay.USD}.Rials()
	if !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("Rials() of dollars: error %v, want ErrInvalidAmount", err)
	}
}

func TestMoneyInTomans(t *testing.T) {
	tests := []struct {
		money   gopay.Money
		want    int64
		wantErr bool
	}{
		{money: gopay.Tomans(1500), want: 1500},
		{money: gopay.Rials(15000), want: 1500},
		{money: gopay.Rials(15005), wantErr: true},
		{money: gopay.Money{Value: 1500, Currency: gopay.EUR}, wantErr: true},
	}
	for _, tt := range tests {
		got, err := tt.money.Tomans()
		if tt.wantErr {
			if !errors.Is(err, gopay.ErrInvalidAmount) {
				t.Errorf("%v.Tomans(): error %v, want ErrInvalidAmount", tt.money, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%v.Tomans() = %d, %v, want %d, nil", tt.money, got, err, tt.want)
		}
	}
}

func TestMoneyDecimal(t *testing.T) {
	tests := []struct {
		money gopay.Money
		want  string
	}{
		{gopay.Money{Value: 1050, Currency: gopay.USD}, "10.50"},
		{gopay.Money{Value: 5, Currency: gopay.EUR}, "0.05"},
		{gopay.Money{Value: -5, Currency: gopay.EUR}, "-0.05"},
		{gopay.Money{Value: 1050, Currency: "JPY"}, "1050"},
		{gopay.Money{Value: 1234, Currency: "KWD"}, "1.234"},
		{gopay.Money{Value: 50000, Currency: gopay.XNO}, "0.050000"},
		{gopay.Rials(250000), "250000"},
		{gopay.Money{Value: 1, Currency: "ABC"}, "0.01"},
	}
	for _, tt := range tests {
		if got := tt.money.Decimal(); got != tt.want {
			t.Errorf("%#v.Decimal() = %q, want %q", tt.money, got, tt.want)
		}
	}
}

func TestMoneyString(t *testing.T) {
	if got, want := (gopay.Money{Value: 1050, Currency: gopay.USD}).String(), "10.50 USD"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestParseMoney(t *testing.T) {
	tests := []struct {
		in       string
		currency gopay.Currency
		want     int64
		wantErr  bool
	}{
		{in: "10.50", currency: gopay.USD, want: 1050},
		{in: "10.5", currency: gopay.USD, want: 1050},
		{in: "10", currency: gopay.USD, want: 1000},
		{in: "0.05", currency: gopay.USD, want: 5},
		{in: "1.230", currency: gopay.USD, want: 123},
		{in: "-2.5", currency: gopay.USD, want: -250},
		{in: "250000", currency: gopay.IRR, want: 250000},
		{in: "1.234", currency: gopay.USD, wantErr: true},
		{in: "", currency: gopay.USD, wantErr: true},
		{in: "1.", currency: gopay.USD, wantErr: true},
		{in: ".5", currency: gopay.USD, wantErr: true},
		{in: "1e3", currency: gopay.USD, wantErr: true},
		{in: "12a", currency: gopay.USD, wantErr: true},
		{in: "99999999999999999999", currency: gopay.USD, wantErr: true},
	}
	for _, tt := range tests {
		got, err := gopay.ParseMoney(tt.in, tt.currency)
		if tt.wantErr {
			if !errors.Is(err, gopay.ErrInvalidAmount) {
				t.Errorf("ParseMoney(%q, %s): error %v, want ErrInvalidAmount", tt.in, tt.currency, err)
			}
			continue
		}
		want := gopay.Money{Value: tt.want, Currency: tt.currency}
		if err != nil || got != want {
			t.Errorf("ParseMoney(%q, %s) = %v, %v, want %v, nil", tt.in, tt.currency, got, err, want)
		}
	}
}

func TestMoneyJSON(t *testing.T) {
	data, err := json.Marshal(gopay.Tomans(1500))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"value":15000,"currency":"IRR"}`; got != want {
		t.Errorf("json.Marshal = %s, want %s", got, want)
	}
}
