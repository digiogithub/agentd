package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

const maxSecret = 8 << 10

type response struct {
	status int
	header http.Header
	body   string
	cut    bool
}

// get makes one GET. allowed judges the address and every redirect, so
// headers never reach a host the human did not approve. Errors carry no URL:
// it may hold a secret a Lua script put there.
func get(ctx context.Context, raw string, headers map[string]string, limit int64, allowed func(*url.URL) bool) (response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return response{}, errors.New("bad url")
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" || !allowed(req.URL) {
		return response{}, fmt.Errorf("host %s is not allowed", req.URL.Host)
	}
	req.Header.Set("User-Agent", "agentd-watch")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if !allowed(r.URL) || via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return fmt.Errorf("redirect to %s://%s is not allowed", r.URL.Scheme, r.URL.Host)
		}
		return nil
	}}
	res, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return response{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return response{}, err
	}
	out := response{status: res.StatusCode, header: res.Header, cut: int64(len(b)) > limit}
	if out.cut {
		b = b[:limit]
	}
	out.body = strings.TrimSpace(strings.ToValidUTF8(string(b), "\uFFFD"))
	return out, nil
}

// defGet is the request of an http or prometheus source: its own host only.
func defGet(ctx context.Context, def proto.WatchSourceDef, raw string, limit int64) (response, error) {
	hdr := map[string]string{}
	for k, v := range def.Headers {
		x, err := expandSecrets(v, func(ref string) (string, error) {
			s, err := readRef(ref, maxSecret)
			return strings.TrimSpace(s), err
		})
		if err != nil {
			return response{}, fmt.Errorf("header %s: %w", k, err)
		}
		hdr[k] = x
	}
	base, err := url.Parse(def.URL)
	if err != nil {
		return response{}, errors.New("bad url")
	}
	return get(ctx, raw, hdr, limit, func(u *url.URL) bool {
		return strings.EqualFold(u.Hostname(), base.Hostname()) && (hostPort(u) == hostPort(base) || u.Scheme == "https" && u.Port() == "" && base.Port() == "")
	})
}

func hostPort(u *url.URL) string {
	p := u.Port()
	if p == "" {
		p = "80"
		if u.Scheme == "https" {
			p = "443"
		}
	}
	return strings.ToLower(u.Hostname()) + ":" + p
}

func pollHTTP(ctx context.Context, def proto.WatchSourceDef, cur cursor) ([]Event, cursor, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	r, err := defGet(ctx, def, def.URL, maxOutput)
	if def.Emit == proto.WatchEmitStatus {
		if ctx.Err() == context.Canceled {
			return nil, cur, ctx.Err()
		}
		code, text := fmt.Sprint(r.status), ""
		if err != nil {
			code, text = "unreachable", err.Error()
		} else if r.status >= 300 {
			text = clip(r.body, 300)
		}
		evs, next := codeEvent("status", "200", code, text, cur)
		return evs, next, nil
	}
	if err != nil {
		return nil, cur, err
	}
	if r.status < 200 || r.status > 299 {
		return nil, cur, fmt.Errorf("HTTP status %d: %s", r.status, clip(r.body, 200))
	}
	return parseOutput(def, r.body, r.cut, cur)
}

const (
	maxSeries = 500
	maxMetric = 4 << 20
)

// pollPrometheus evaluates the query: a series that appears is "firing", one
// that goes is "resolved". What already fires at the first look is reported.
func pollPrometheus(ctx context.Context, def proto.WatchSourceDef, cur cursor) ([]Event, cursor, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	u, err := url.Parse(def.URL)
	if err != nil {
		return nil, cur, errors.New("bad url")
	}
	u = u.JoinPath("api/v1/query")
	q := u.Query()
	q.Set("query", def.Query)
	u.RawQuery = q.Encode()
	r, err := defGet(ctx, def, u.String(), maxMetric)
	if err != nil {
		return nil, cur, err
	}
	var a struct {
		Status, Error string
		Data          struct {
			ResultType string
			Result     json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(r.body), &a); err != nil || r.status != http.StatusOK || a.Status != "success" {
		return nil, cur, fmt.Errorf("prometheus answered %d: %s", r.status, clip(a.Error, 300))
	}
	type series struct {
		Metric map[string]string
		Value  [2]any
	}
	var list []series
	switch a.Data.ResultType {
	case "vector":
		err = json.Unmarshal(a.Data.Result, &list)
	case "scalar":
		var v [2]any
		err = json.Unmarshal(a.Data.Result, &v)
		list = []series{{Value: v}}
	default:
		err = fmt.Errorf("the query must give an instant vector, not %q", a.Data.ResultType)
	}
	if err != nil {
		return nil, cur, err
	}
	if len(list) > maxSeries {
		return nil, cur, fmt.Errorf("%d series: narrow the query (at most %d)", len(list), maxSeries)
	}
	was := map[string]map[string]string{}
	if len(cur.State) > 0 {
		if err := json.Unmarshal(cur.State, &was); err != nil {
			return nil, cur, err
		}
	}
	now := time.Now()
	event := func(state string, m map[string]string, value string) Event {
		f := map[string]string{"event": state}
		var labels []string
		for _, k := range sortedKeys(m) {
			if k != "__name__" {
				labels = append(labels, fmt.Sprintf("%s=%q", k, m[k]))
			}
			if k != "event" && k != "value" {
				f[k] = m[k]
			}
		}
		text := state + " " + m["__name__"] + "{" + strings.Join(labels, ", ") + "}"
		if value != "" {
			f["value"], text = value, text+" = "+value
		}
		return Event{Time: now, Text: clip(text, maxText), Fields: f, Raw: true}
	}
	is := map[string]map[string]string{}
	var evs []Event
	for _, s := range list {
		b, _ := json.Marshal(s.Metric)
		k := hash(string(b))
		is[k] = s.Metric
		if was[k] == nil {
			v, _ := s.Value[1].(string)
			evs = append(evs, event("firing", s.Metric, v))
		}
		if is[k] == nil {
			is[k] = map[string]string{}
		}
	}
	for k, m := range was {
		if is[k] == nil {
			evs = append(evs, event("resolved", m, ""))
		}
	}
	st, err := json.Marshal(is)
	return evs, cursor{Primed: true, State: st}, err
}
