package watch

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

const (
	hookPerMin   = 120 // accepted requests of one source
	hookBadPerMn = 60  // refused requests, all together
	maxHookIDs   = 1000
)

func (e *Engine) hookBase() string {
	if e.o.Hooks == nil {
		return ""
	}
	return "http://" + e.o.Hooks.Addr().String()
}

// serveHooks serves the listener until ctx ends and no request is left.
func (e *Engine) serveHooks(ctx context.Context) {
	s := &http.Server{Handler: e.hookHandler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if s.Shutdown(sctx) != nil {
			_ = s.Close()
		}
	}()
	if err := s.Serve(e.o.Hooks); err != nil && !errors.Is(err, http.ErrServerClosed) {
		e.o.Log.Error("webhook listener stopped", "err", err)
	}
	if ctx.Err() != nil {
		<-done
	}
}

// perMinute counts events in the current minute by name.
type perMinute struct {
	mu   sync.Mutex
	from time.Time
	n    map[string]int
}

func (p *perMinute) over(name string, limit int, add bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := time.Now(); now.Sub(p.from) >= time.Minute {
		p.from, p.n = now, map[string]int{}
	}
	if p.n[name] >= limit {
		return true
	}
	if add {
		p.n[name]++
	}
	return false
}

func (e *Engine) hookHandler() http.Handler {
	var rate perMinute
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook/{source}", func(w http.ResponseWriter, r *http.Request) {
		if rate.over("", hookBadPerMn, false) {
			http.Error(w, "too many refused requests", http.StatusTooManyRequests)
			return
		}
		name := r.PathValue("source")
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOutput))
		if err != nil {
			http.Error(w, "body too large or incomplete", http.StatusRequestEntityTooLarge)
			return
		}
		e.mu.Lock()
		var def proto.WatchSourceDef
		token := ""
		if s := e.sources[name]; s != nil && s.Active != nil && s.Active.Type == proto.WatchTypeWebhook {
			def, token = *s.Active, s.Token
		}
		e.mu.Unlock()
		// One answer for an unknown source and a wrong secret.
		if token == "" || !hookAuth(r, body, token) {
			rate.over("", hookBadPerMn, true)
			http.Error(w, "unknown source or wrong secret", http.StatusUnauthorized)
			return
		}
		if rate.over(name, hookPerMin, true) {
			w.Header().Set("Retry-After", "60")
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		evs, err := hookEvents(r, def, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		e.acceptHook(name, deliveryID(r), evs)
		w.WriteHeader(http.StatusAccepted) // the events are stored
	})
	return mux
}

// hookAuth accepts what the usual senders can do: a bearer token (Grafana,
// Alertmanager), GitLab's token header, or GitHub's HMAC of the body.
func hookAuth(r *http.Request, body []byte, token string) bool {
	if sig, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256="); ok {
		got, err := hex.DecodeString(sig)
		m := hmac.New(sha256.New, []byte(token))
		m.Write(body)
		return err == nil && hmac.Equal(got, m.Sum(nil))
	}
	got := r.Header.Get("X-Gitlab-Token")
	if a, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		got = a
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// deliveryID identifies a delivery the sender may repeat ("" = it does not say).
func deliveryID(r *http.Request) string {
	for _, h := range []string{"X-GitHub-Delivery", "X-Gitlab-Event-UUID", "Idempotency-Key", "Webhook-Id"} {
		if v := r.Header.Get(h); v != "" {
			return h + v
		}
	}
	return ""
}

func hookEvents(r *http.Request, def proto.WatchSourceDef, body []byte) ([]Event, error) {
	kind := ""
	for _, h := range []string{"X-GitHub-Event", "X-Gitlab-Event"} {
		if v := r.Header.Get(h); v != "" {
			kind = clip(v, 100)
		}
	}
	evs, err := jsonItems(body, def.Items, "", time.Now())
	if err != nil {
		if def.Items != "" || strings.Contains(r.Header.Get("Content-Type"), "json") {
			return nil, err
		}
		t := strings.TrimSpace(strings.ToValidUTF8(string(body), "\uFFFD"))
		evs = []Event{{Time: time.Now(), Text: clip(t, maxText), Fields: map[string]string{}}}
	}
	for i := range evs {
		ev := &evs[i]
		ev.Key = ""
		if kind != "" {
			if ev.Fields == nil {
				ev.Fields = map[string]string{}
			}
			ev.Fields["hook_event"] = kind
			ev.Title = strings.TrimSpace(kind + " " + ev.Title)
		}
	}
	return evs, nil
}

// acceptHook stores the events, once per delivery.
func (e *Engine) acceptHook(name, id string, evs []Event) {
	if id != "" {
		id = hash(id)
		e.mu.Lock()
		if s := e.sources[name]; s != nil {
			for _, k := range s.Seen {
				if k == id {
					e.mu.Unlock()
					return
				}
			}
		}
		e.mu.Unlock()
	}
	e.onEvents(context.Background(), name, evs)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.runtimeOf(name).lastRun = e.o.now()
	if s := e.sources[name]; s != nil && id != "" {
		s.Seen = append(s.Seen, id)
		if n := len(s.Seen) - maxHookIDs; n > 0 {
			s.Seen = append([]string{}, s.Seen[n:]...)
		}
		e.saveSource(s)
	}
}
