package gopay_test

import (
	"encoding/json"
	"testing"

	"github.com/shetabit/gopay"
)

func TestTransactionJSONRoundTrip(t *testing.T) {
	tx := gopay.Transaction{
		Gateway:     "zarinpal",
		ID:          "A0000000000000000000000000000000000",
		OrderID:     "42",
		Amount:      gopay.Tomans(25000),
		ReferenceID: "201",
		Kind:        "11",
	}

	data, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"gateway":"zarinpal","id":"A0000000000000000000000000000000000","orderId":"42",` +
		`"amount":{"value":250000,"currency":"IRR"},"referenceId":"201","kind":"11"}`
	if string(data) != want {
		t.Errorf("json.Marshal = %s\nwant %s", data, want)
	}

	var back gopay.Transaction
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back != tx {
		t.Errorf("round trip = %+v, want %+v", back, tx)
	}
}

func TestReceiptJSONHasTheFieldsOfItsTransaction(t *testing.T) {
	receipt := gopay.Receipt{
		Transaction: gopay.Transaction{Gateway: "sep", ID: "T1", Amount: gopay.Rials(1000), ReferenceID: "RRN1"},
		Card:        "603799******1234",
		Details:     map[string]string{"TraceNo": "7"},
	}

	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"gateway":"sep","id":"T1","orderId":"","amount":{"value":1000,"currency":"IRR"},` +
		`"referenceId":"RRN1","card":"603799******1234","details":{"TraceNo":"7"}}`
	if string(data) != want {
		t.Errorf("json.Marshal = %s\nwant %s", data, want)
	}
}
