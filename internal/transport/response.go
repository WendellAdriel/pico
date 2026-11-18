package transport

import (
	"errors"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// Response is Composer's Http\Response: the status, header lines and body of a finished request.
// A request made with Copy leaves Body empty and writes the file instead.
type Response struct {
	URL        string
	StatusCode int
	// Headers holds the status line, then one "Name: value" line per header value.
	Headers []string
	Body    []byte
}

var statusLine = lazyregexp.New(`^[hH][tT][tT][pP]/\S+ \d+`)

// StatusMessage is the response's status line, such as "HTTP/1.1 404 Not Found".
func (r *Response) StatusMessage() string {
	value := ""
	for _, header := range r.Headers {
		if statusLine.MatchString(header) {
			value = header
		}
	}
	return value
}

// Header returns the last value of the named header, as Response::findHeaderValue does.
func (r *Response) Header(name string) (string, bool) {
	return FindHeader(r.Headers, name)
}

// FindHeader returns the last value of the named header in header lines.
func FindHeader(headers []string, name string) (string, bool) {
	value, found := "", false
	for _, header := range headers {
		if len(header) <= len(name) || header[len(name)] != ':' || !asciiEqualFold(header[:len(name)], name) {
			continue
		}
		v := strings.Trim(header[len(name)+1:], " \t\n\r\v\f")
		if v != "" {
			value, found = v, true
		}
	}
	return value, found
}

// DecodeJSON parses the body as Composer's JsonFile does, without echoing the body in errors.
func (r *Response) DecodeJSON() (any, error) {
	data, err := jsonfile.ParseJSON(string(r.Body), r.URL)
	if parsing := (*jsonfile.ParsingError)(nil); errors.As(err, &parsing) {
		return nil, &jsonfile.ParsingError{Message: `"` + Sanitize(r.URL) + `" does not contain valid JSON`, File: Sanitize(r.URL)}
	}
	return data, err
}
