// Package soap calls the SOAP 1.1 services of the gateways that have no
// other API.
package soap

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/shetabit/gopay/internal/httpx"
)

// Request is the body of a SOAP request: an operation and its params.
type Request struct {
	Namespace string // the namespace of the operation
	Operation string
	Qualified bool // whether the params are in the namespace of the operation, as in document/literal services
	Encoded   bool // whether the service is rpc/encoded, which takes the SOAP encoding style
	Params    []Param
}

// Param is a parameter of a SOAP request: a value, or other params.
type Param struct {
	Name   string
	Value  string
	Type   string  // the xsi:type of the value, such as "xsd:string", for the services that need it
	Params []Param // the params in this one, instead of a value
}

// Fault is the error a SOAP service answers with.
type Fault struct {
	Code   string
	String string
}

func (f *Fault) Error() string {
	return "SOAP fault " + f.Code + ": " + f.String
}

// Answer is the body of the answer of a SOAP service.
type Answer struct {
	values map[string]string
}

// Get returns the text of the first element with the local name given that
// has no other elements in it.
func (a *Answer) Get(name string) string {
	return a.values[name]
}

// Has reports whether the answer has such an element.
func (a *Answer) Has(name string) bool {
	_, ok := a.values[name]
	return ok
}

// Call posts the request to the service at url, with the SOAP action given,
// and reads its answer. It returns a *Fault for a fault of the service.
func Call(ctx context.Context, client httpx.Client, url, action string, req Request) (*Answer, error) {
	header := http.Header{
		"Content-Type": {"text/xml; charset=utf-8"},
		"Soapaction":   {`"` + action + `"`},
	}
	resp, err := client.Do(ctx, http.MethodPost, url, header, envelope(req))
	if err != nil {
		return nil, err
	}
	answer, fault, err := parse(resp.Body)
	switch {
	case err != nil:
		return nil, resp.Unexpected(err)
	case fault != nil:
		return nil, fault
	case !resp.OK():
		return nil, resp.Unexpected(errors.New("the service failed"))
	}
	return answer, nil
}

func envelope(req Request) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header)
	b.WriteString(`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"` +
		` xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">`)
	b.WriteString("<soap:Body>")
	name := req.Operation
	switch {
	case req.Qualified:
		fmt.Fprintf(&b, `<%s xmlns="%s"`, name, escape(req.Namespace))
	case req.Namespace != "":
		name = "ns:" + name
		fmt.Fprintf(&b, `<%s xmlns:ns="%s"`, name, escape(req.Namespace))
	default:
		fmt.Fprintf(&b, "<%s", name)
	}
	if req.Encoded {
		b.WriteString(` soap:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"`)
	}
	b.WriteString(">")
	writeParams(&b, req.Params)
	fmt.Fprintf(&b, "</%s>", name)
	b.WriteString("</soap:Body></soap:Envelope>")
	return b.Bytes()
}

func writeParams(b *bytes.Buffer, params []Param) {
	for _, p := range params {
		b.WriteString("<" + p.Name)
		if p.Type != "" {
			fmt.Fprintf(b, ` xsi:type="%s"`, escape(p.Type))
		}
		b.WriteString(">")
		if p.Params != nil {
			writeParams(b, p.Params)
		} else {
			b.WriteString(escape(p.Value))
		}
		b.WriteString("</" + p.Name + ">")
	}
}

func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// parse reads the texts of the elements of an envelope that have no other
// elements in them, or the fault of the envelope.
func parse(data []byte) (*Answer, *Fault, error) {
	type element struct {
		name   string
		parent bool
		text   strings.Builder
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var open []*element
	values := map[string]string{}
	fault, root := false, false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if len(open) == 0 {
				if root || token.Name.Local != "Envelope" {
					return nil, nil, errors.New("not a SOAP envelope")
				}
				root = true
			} else {
				open[len(open)-1].parent = true
			}
			fault = fault || token.Name.Local == "Fault"
			open = append(open, &element{name: token.Name.Local})
		case xml.CharData:
			if len(open) > 0 {
				open[len(open)-1].text.Write(token)
			}
		case xml.EndElement:
			e := open[len(open)-1]
			open = open[:len(open)-1]
			if _, seen := values[e.name]; !e.parent && !seen {
				values[e.name] = strings.TrimSpace(e.text.String())
			}
		}
	}
	if !root || len(open) > 0 {
		return nil, nil, errors.New("not a SOAP envelope")
	}
	if fault {
		return nil, &Fault{Code: values["faultcode"], String: values["faultstring"]}, nil
	}
	return &Answer{values: values}, nil, nil
}
