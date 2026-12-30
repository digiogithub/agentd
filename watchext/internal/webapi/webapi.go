// Package webapi has what the extensions that call a web API share.
package webapi

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const maxBody = 8 << 20

// Error is an answer other than 2xx.
type Error struct {
	Status     int
	RetryAfter string
	Body       []byte
}

func (e *Error) Error() string {
	s := fmt.Sprintf("HTTP %d", e.Status)
	if e.Status == http.StatusTooManyRequests {
		s += " (too many requests"
		if e.RetryAfter != "" {
			s += ", retry after " + e.RetryAfter + "s"
		}
		s += ")"
	}
	return s
}

// Status is the HTTP status err carries (0 = none).
func Status(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// Do sends a request and returns the body of a 2xx answer. It follows no
// redirect, which would take the credentials elsewhere, and its errors never
// carry the address.
func Do(ctx context.Context, method, addr string, header map[string]string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, addr, body)
	if err != nil {
		return nil, errors.New("bad address")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBody {
		return nil, fmt.Errorf("answer larger than %d bytes", maxBody)
	}
	if res.StatusCode/100 != 2 {
		return nil, &Error{Status: res.StatusCode, RetryAfter: res.Header.Get("Retry-After"), Body: b}
	}
	return b, nil
}

// List splits an option that holds several values.
func List(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

var (
	dropRe  = regexp.MustCompile(`(?is)<(style|script)\b.*?</(style|script)>|<!--.*?-->`)
	breakRe = regexp.MustCompile(`(?i)<(br|/p|/div|/li|/tr|/h[1-6])\b[^>]*>`)
	tagRe   = regexp.MustCompile(`<[^>]*>`)
)

// Text is the text of an HTML fragment.
func Text(h string) string {
	h = tagRe.ReplaceAllString(breakRe.ReplaceAllString(dropRe.ReplaceAllString(h, ""), "\n"), "")
	var out []string
	for _, l := range strings.Split(html.UnescapeString(h), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
