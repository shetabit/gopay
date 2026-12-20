package gopay

import (
	"bytes"
	"html/template"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Redirect tells how to send the payer to the gateway: with a GET request, or
// with a form posted from their browser.
//
// Use ServeHTTP to send the payer there from a handler, or send the Redirect
// as JSON to a client that does it itself.
type Redirect struct {
	Method string            `json:"method"` // http.MethodGet or http.MethodPost; empty means GET
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields,omitempty"` // the parameters to send
}

// ServeHTTP sends the payer to the gateway. It answers a GET redirect with
// 303 See Other, and a POST redirect with a page that posts the form.
func (r Redirect) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r.isGet() {
		http.Redirect(w, req, r.location(), http.StatusSeeOther)
		return
	}
	var page bytes.Buffer
	if err := r.WriteHTML(&page); err != nil {
		http.Error(w, "the payment page could not be written", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = page.WriteTo(w)
}

// WriteHTML writes a page that sends the payer to the gateway as soon as it
// loads: a form with a button, which a script submits.
func (r Redirect) WriteHTML(w io.Writer) error {
	page := redirectPage{Method: "post", Action: r.URL}
	fields := r.Fields
	if r.isGet() {
		page.Method = "get"
		// A GET form replaces the query of its action, so it has to send it.
		if u, err := url.Parse(r.URL); err == nil && u.RawQuery != "" {
			fields = r.withQuery(u.Query())
			u.RawQuery = ""
			page.Action = u.String()
		}
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		page.Fields = append(page.Fields, redirectField{Name: name, Value: fields[name]})
	}
	return redirectTemplate.Execute(w, page)
}

func (r Redirect) isGet() bool {
	return r.Method == "" || strings.EqualFold(r.Method, http.MethodGet)
}

// location returns the URL of a GET redirect, with the fields in its query.
func (r Redirect) location() string {
	if len(r.Fields) == 0 {
		return r.URL
	}
	u, err := url.Parse(r.URL)
	if err != nil {
		return r.URL
	}
	query := url.Values{}
	for name, value := range r.withQuery(u.Query()) {
		query.Set(name, value)
	}
	u.RawQuery = query.Encode()
	return u.String()
}

// withQuery returns the fields with the parameters of query they do not have.
func (r Redirect) withQuery(query url.Values) map[string]string {
	fields := make(map[string]string, len(query)+len(r.Fields))
	for name := range query {
		fields[name] = query.Get(name)
	}
	maps.Copy(fields, r.Fields)
	return fields
}

type redirectPage struct {
	Method string
	Action string
	Fields []redirectField
}

type redirectField struct {
	Name  string
	Value string
}

var redirectTemplate = template.Must(template.New("redirect").Parse(`<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Redirecting to the payment gateway</title>
</head>
<body>
<form method="{{.Method}}" action="{{.Action}}">
{{- range .Fields}}
<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{- end}}
<p>Redirecting you to the payment gateway…</p>
<button type="submit">Continue to the gateway</button>
</form>
<script>document.forms[0].submit();</script>
</body>
</html>
`))
