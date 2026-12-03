package app

import "sync"

// Drafts keeps the text typed in a chat composer per session (host + session,
// Session.Key()) while the user looks at another view, until it is sent or
// cleared. In memory only.
type Drafts struct {
	mu sync.Mutex
	m  map[string]string
}

// Get returns the draft of key ("" when none).
func (d *Drafts) Get(key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.m[key]
}

// Set stores the draft of key; an empty text removes it.
func (d *Drafts) Set(key, text string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if text == "" {
		delete(d.m, key)
		return
	}
	if d.m == nil {
		d.m = map[string]string{}
	}
	d.m[key] = text
}
