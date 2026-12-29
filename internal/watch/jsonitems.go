package watch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxFields = 200

func decodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // ids keep every digit
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("not JSON: more than one document")
	}
	return v, nil
}

// at walks a dotted path ("data.items"); "" is v itself.
func at(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	for p := range strings.SplitSeq(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			c, ok := x[p]
			if !ok {
				return nil, false
			}
			v = c
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func scalar(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}

// jsonItems makes an event of each element of the array at path (one of the
// value itself when it is not an array). Event.Key identifies the element: its
// field key, or its whole content.
func jsonItems(b []byte, path, key string, now time.Time) ([]Event, error) {
	doc, err := decodeJSON(b)
	if err != nil {
		return nil, err
	}
	v, ok := at(doc, path)
	if !ok {
		return nil, fmt.Errorf("the JSON has no %q", path)
	}
	list, ok := v.([]any)
	if !ok {
		if v == nil {
			return nil, nil // "items": null
		}
		list = []any{v}
	}
	out := make([]Event, 0, len(list))
	for _, it := range list {
		e := jsonEvent(it, now)
		if key != "" {
			kv, _ := at(it, key)
			k, ok := scalar(kv)
			if !ok {
				return nil, fmt.Errorf("an item has no field %q", key)
			}
			e.Key = k
		}
		out = append(out, e)
	}
	return out, nil
}

// jsonEvent reads the usual names of a title, a text and a link; without them
// the text is the JSON itself. Every scalar is a field for the filters.
func jsonEvent(v any, now time.Time) Event {
	raw, _ := json.Marshal(v)
	e := Event{Key: string(raw), Time: now}
	pick := func(names ...string) string {
		for _, n := range names {
			if x, ok := at(v, n); ok {
				if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
		return ""
	}
	e.Title = clip(pick("title", "subject", "name", "labels.alertname"), 200)
	e.Text = clip(pick("text", "message", "annotations.summary", "annotations.description", "summary", "snippet", "description", "body"), maxText)
	e.Link = clip(pick("html_url", "link", "url", "generatorURL"), 500)
	e.Fields = flatten(v)
	if e.Text == "" {
		e.Title, e.Text, e.Raw = "", clip(string(raw), maxText), true
	} else if len(e.Fields) > 20 {
		e.Raw = true
	}
	return e
}

// flatten lists the scalars of v by dotted path, the shallow ones first.
func flatten(v any) map[string]string {
	type node struct {
		path string
		v    any
	}
	out := map[string]string{}
	level := []node{{"", v}}
	for depth := 0; depth < 5 && len(level) > 0; depth++ {
		var next []node
		for _, n := range level {
			if s, ok := scalar(n.v); ok {
				if n.path != "" && len(out) < maxFields {
					out[n.path] = clip(s, 200)
				}
				continue
			}
			join := func(k string) string {
				if n.path == "" {
					return k
				}
				return n.path + "." + k
			}
			switch x := n.v.(type) {
			case map[string]any:
				for k, c := range x {
					next = append(next, node{join(k), c})
				}
			case []any:
				for i, c := range x[:min(len(x), 10)] {
					next = append(next, node{join(strconv.Itoa(i)), c})
				}
			}
		}
		sort.Slice(next, func(i, j int) bool { return next[i].path < next[j].path })
		level = next
	}
	return out
}
