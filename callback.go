package gopay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
)

const (
	maxCallbackBody   = 1 << 20  // bytes of a JSON body
	maxCallbackMemory = 10 << 20 // bytes of a multipart form kept in memory
)

// CallbackParams returns the parameters of the request with which the gateway
// sent the payer back: the query of its URL, and its form or the fields of
// its JSON object. The values of the body come before those of the query.
//
// Pass them to Verify.
func CallbackParams(r *http.Request) (url.Values, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	body := url.Values{}
	switch mediaType {
	case "application/json":
		if err := readJSONObject(r.Body, body); err != nil {
			return nil, fmt.Errorf("gopay: read the callback: %w", err)
		}
	case "multipart/form-data":
		if err := r.ParseMultipartForm(maxCallbackMemory); err != nil {
			return nil, fmt.Errorf("gopay: read the callback: %w", err)
		}
		body = r.MultipartForm.Value
	default:
		if err := r.ParseForm(); err != nil {
			return nil, fmt.Errorf("gopay: read the callback: %w", err)
		}
		body = r.PostForm
	}
	params := make(url.Values, len(body))
	for name, values := range body {
		params[name] = append(params[name], values...)
	}
	for name, values := range r.URL.Query() {
		params[name] = append(params[name], values...)
	}
	return params, nil
}

// readJSONObject adds the fields of the JSON object in r to params: strings as
// they are, other values as JSON.
func readJSONObject(r io.Reader, params url.Values) error {
	var object map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r, maxCallbackBody)).Decode(&object); err != nil {
		return err
	}
	for name, raw := range object {
		var text string
		switch {
		case json.Unmarshal(raw, &text) == nil:
		case bytes.Equal(raw, []byte("null")):
		default:
			var compact bytes.Buffer
			if err := json.Compact(&compact, raw); err != nil {
				return err
			}
			text = compact.String()
		}
		params.Set(name, text)
	}
	return nil
}
