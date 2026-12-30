package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// waPayload is what Meta posts for a WhatsApp Business number (Cloud API).
type waPayload struct {
	Object string
	Entry  []struct {
		Changes []struct {
			Field string
			Value struct {
				Metadata struct {
					Display string `json:"display_phone_number"`
				}
				Contacts []struct {
					WaID    string `json:"wa_id"`
					Profile struct{ Name string }
				}
				Messages []map[string]json.RawMessage
			}
		}
	}
}

// waEvents makes an event of each message a client sent. Delivery statuses
// and what the business itself wrote give none. Event.Key is the message id:
// Meta repeats what it believes lost during days.
func waEvents(body []byte) ([]Event, error) {
	var p waPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, errors.New("not a WhatsApp notification")
	}
	if p.Object != "whatsapp_business_account" {
		return nil, fmt.Errorf("not a WhatsApp notification: object %q", clip(p.Object, 50))
	}
	var out []Event
	for _, e := range p.Entry {
		for _, c := range e.Changes {
			if c.Field != "messages" {
				continue
			}
			names := map[string]string{}
			for _, k := range c.Value.Contacts {
				names[k.WaID] = k.Profile.Name
			}
			for _, m := range c.Value.Messages {
				str := func(k string) string {
					var s string
					_ = json.Unmarshal(m[k], &s)
					return s
				}
				id, from, kind := str("id"), str("from"), str("type")
				if id == "" || kind == "reaction" {
					continue
				}
				who := from
				if n := names[from]; n != "" {
					who = n + " (" + from + ")"
				}
				at := time.Now()
				if s, err := strconv.ParseInt(str("timestamp"), 10, 64); err == nil {
					at = time.Unix(s, 0)
				}
				out = append(out, Event{Key: id, Time: at, Title: clip(who, 200) + ":", Text: clip(waText(kind, m[kind]), maxText),
					Fields: map[string]string{"from": clip(from, 200), "from_name": clip(names[from], 200), "to": clip(c.Value.Metadata.Display, 200),
						"type": clip(kind, 100), "id": clip(id, 200), "hook_event": "messages"}})
			}
		}
	}
	return out, nil
}

// waText is the text of a message of any type.
func waText(kind string, raw json.RawMessage) string {
	type titled struct{ Title string }
	var b struct {
		Body, Caption, Filename, Text, Name, Address string
		ButtonReply                                  titled `json:"button_reply"`
		ListReply                                    titled `json:"list_reply"`
	}
	_ = json.Unmarshal(raw, &b)
	if kind == "text" {
		return b.Body
	}
	var parts []string
	for _, s := range []string{b.Filename, b.Caption, b.Text, b.ButtonReply.Title, b.ListReply.Title, b.Name, b.Address} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.TrimSpace("[" + kind + "] " + strings.Join(parts, " "))
}
