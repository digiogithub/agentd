package watch

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

func norm(t *testing.T, d proto.WatchSourceDef) proto.WatchSourceDef {
	t.Helper()
	d, err := normalize(d)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// text is what the events say, one per line.
func text(evs []Event) string {
	var b strings.Builder
	for _, e := range evs {
		b.WriteString(e.line() + "\n")
	}
	return b.String()
}

func TestNormalizeTypes(t *testing.T) {
	dir := t.TempDir()
	lua := "function poll(s) end"
	for name, c := range map[string]struct {
		d  proto.WatchSourceDef
		ok bool
	}{
		"http":              {proto.WatchSourceDef{Type: "http", URL: "https://x.example/a"}, true},
		"http items":        {proto.WatchSourceDef{Type: "http", URL: "https://x.example/a", Items: "data", Key: "id"}, true},
		"items, not json":   {proto.WatchSourceDef{Type: "http", URL: "https://x.example/a", Items: "data", Emit: "change"}, false},
		"http exit":         {proto.WatchSourceDef{Type: "http", URL: "https://x.example/a", Emit: "exit"}, false},
		"hidden command":    {proto.WatchSourceDef{Type: "http", URL: "https://x.example/a", Cmd: []string{"rm"}}, false},
		"exec with allow":   {proto.WatchSourceDef{Cmd: []string{"true"}, Cwd: dir, Allow: []string{"env:X"}}, false},
		"exec status":       {proto.WatchSourceDef{Cmd: []string{"true"}, Cwd: dir, Emit: "status"}, false},
		"scheme":            {proto.WatchSourceDef{Type: "http", URL: "file:///etc/passwd"}, false},
		"userinfo":          {proto.WatchSourceDef{Type: "http", URL: "https://u:p@x.example"}, false},
		"literal secret":    {proto.WatchSourceDef{Type: "http", URL: "https://x.example", Headers: map[string]string{"X-Api-Key": "abc"}}, false},
		"secret reference":  {proto.WatchSourceDef{Type: "http", URL: "https://x.example", Headers: map[string]string{"X-Api-Key": "${env:K}"}}, true},
		"agentd's token":    {proto.WatchSourceDef{Type: "http", URL: "https://x.example", Headers: map[string]string{"X": "${env:AGENTD_TOKEN}"}}, false},
		"relative file":     {proto.WatchSourceDef{Type: "http", URL: "https://x.example", Headers: map[string]string{"X": "${file:../k}"}}, false},
		"header injection":  {proto.WatchSourceDef{Type: "http", URL: "https://x.example", Headers: map[string]string{"X": "a\r\nY: b"}}, false},
		"prometheus":        {proto.WatchSourceDef{Type: "prometheus", URL: "http://127.0.0.1:9090", Query: "up == 0"}, true},
		"prometheus, empty": {proto.WatchSourceDef{Type: "prometheus", URL: "http://127.0.0.1:9090"}, false},
		"webhook":           {proto.WatchSourceDef{Type: "webhook", Items: "alerts"}, true},
		"webhook every":     {proto.WatchSourceDef{Type: "webhook", EverySec: 60}, false},
		"lua":               {proto.WatchSourceDef{Type: "lua", Script: lua, Allow: []string{"host:x.example", "host:x.example:8080", "run:git log", "file:/etc/hosts", "env:X"}}, true},
		"lua syntax":        {proto.WatchSourceDef{Type: "lua", Script: "function poll("}, false},
		"lua any host":      {proto.WatchSourceDef{Type: "lua", Script: lua, Allow: []string{"host:*"}}, false},
		"lua relative run":  {proto.WatchSourceDef{Type: "lua", Script: lua, Allow: []string{"run:./x"}}, false},
		"lua bad kind":      {proto.WatchSourceDef{Type: "lua", Script: lua, Allow: []string{"net:x"}}, false},
		"lua empty run":     {proto.WatchSourceDef{Type: "lua", Script: lua, Allow: []string{"run: "}}, false},
		"unknown":           {proto.WatchSourceDef{Type: "agentd"}, false},
	} {
		if _, err := normalize(c.d); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestHashOfOldSourcesIsStable(t *testing.T) {
	// Approvals made by v0.30.0 must survive: this JSON is what it hashed.
	d := norm(t, proto.WatchSourceDef{Cmd: []string{"true"}, Cwd: "/"})
	if h := hash(`{"type":"exec","cmd":["true"],"cwd":"/","every_sec":60,"timeout_sec":30,"emit":"lines"}`); defHash(d) != h {
		t.Fatalf("hash = %s, want %s", defHash(d), h)
	}
}

func TestHTTPSource(t *testing.T) {
	var body atomic.Value
	var status atomic.Int32
	status.Store(200)
	body.Store(`{"data":[{"id":1,"title":"old"}]}`)
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(int(status.Load()))
		fmt.Fprint(w, body.Load())
	}))
	defer srv.Close()
	key := filepath.Join(t.TempDir(), "k")
	write(t, key, "s3cret\n", 0o600)
	ctx := context.Background()
	d := norm(t, proto.WatchSourceDef{Type: "http", URL: srv.URL, Items: "data", Key: "id", Headers: map[string]string{"Authorization": "Bearer ${file:" + key + "}"}})
	evs, cur, err := pollHTTP(ctx, d, cursor{})
	if err != nil || len(evs) != 0 || auth.Load() != "Bearer s3cret" {
		t.Fatalf("baseline: %v %v %v", evs, err, auth.Load())
	}
	body.Store(`{"data":[{"id":1,"title":"old, edited"},{"id":12345678901234567890,"title":"new","body":"b","user":{"login":"ana"},"html_url":"https://x.example/2"}]}`)
	evs, cur, err = pollHTTP(ctx, d, cur)
	if err != nil || len(evs) != 1 || evs[0].line() != "new b" || evs[0].Fields["user.login"] != "ana" || evs[0].Key != "12345678901234567890" || evs[0].Link != "https://x.example/2" {
		t.Fatalf("new item: %+v %v", evs, err)
	}
	status.Store(503)
	if _, c, err := pollHTTP(ctx, d, cur); err == nil || len(c.Seen) != 2 {
		t.Fatalf("a failure must keep the cursor: %v %v", c, err)
	}
	s := norm(t, proto.WatchSourceDef{Type: "http", URL: srv.URL, Emit: "status"})
	evs, cur, _ = pollHTTP(ctx, s, cursor{})
	if len(evs) != 1 || evs[0].Title != "status 200 -> 503" {
		t.Fatalf("status: %+v", evs)
	}
	srv.Close()
	if evs, _, err = pollHTTP(ctx, s, cur); err != nil || len(evs) != 1 || evs[0].Fields["status"] != "unreachable" {
		t.Fatalf("unreachable: %+v %v", evs, err)
	}
}

func TestRedirectKeepsHeadersHome(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	d := norm(t, proto.WatchSourceDef{Type: "http", URL: srv.URL})
	if _, _, err := pollHTTP(context.Background(), d, cursor{}); err == nil || !strings.Contains(err.Error(), "not allowed") || leaked.Load() {
		t.Fatalf("err = %v, leaked = %v", err, leaked.Load())
	}
}

func TestPrometheusSource(t *testing.T) {
	var result atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prom/api/v1/query" || r.URL.Query().Get("query") != "up == 0" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"status":"error","error":"bad query"}`)
			return
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, result.Load())
	}))
	defer srv.Close()
	a, b := `{"metric":{"__name__":"up","job":"api"},"value":[1,"0"]}`, `{"metric":{"__name__":"up","job":"db"},"value":[1,"0"]}`
	d := norm(t, proto.WatchSourceDef{Type: "prometheus", URL: srv.URL + "/prom/", Query: "up == 0"})
	cur := cursor{}
	for i, c := range []struct{ result, want string }{
		{a, "firing up{job=\"api\"} = 0\n"}, {a, ""}, {a + "," + b, "firing up{job=\"db\"} = 0\n"}, {b, "resolved up{job=\"api\"}\n"}, {"", "resolved up{job=\"db\"}\n"},
		{`{"metric":{},"value":[1,"7"]}`, "firing {} = 7\n"}, {`{"metric":{},"value":[1,"8"]}`, ""},
	} {
		result.Store(c.result)
		evs, next, err := pollPrometheus(context.Background(), d, cur)
		if err != nil || text(evs) != c.want {
			t.Fatalf("%d: %q %v", i, text(evs), err)
		}
		cur = next
	}
	d.Query = "nope"
	if _, _, err := pollPrometheus(context.Background(), d, cur); err == nil || !strings.Contains(err.Error(), "bad query") {
		t.Fatalf("err = %v", err)
	}
}

func luaPoll(t *testing.T, script string, cur cursor, allow ...string) ([]Event, cursor, error) {
	t.Helper()
	d := norm(t, proto.WatchSourceDef{Type: "lua", Script: script, Allow: allow, TimeoutSec: 2})
	return pollLua(context.Background(), slog.New(slog.DiscardHandler), d, cur)
}

func TestLuaSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"jobs":[{"id":"a","ok":true},{"id":"b","ok":false,"why":null}],"auth":%q}`, r.Header.Get("Authorization"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv("WATCH_TEST_TOKEN", "tok")
	script := `
function poll(state)
  state.runs = (state.runs or 0) + 1
  local r = http.get("` + srv.URL + `/jobs", {headers = {Authorization = "Bearer " .. env("WATCH_TEST_TOKEN")}})
  local doc = json.decode(r.body)
  assert(r.status == 200 and doc.auth == "Bearer tok")
  for _, j in ipairs(doc.jobs) do
    if not j.ok then emit{key = j.id .. state.runs, title = "job " .. j.id, text = "failed", fields = {id = j.id, runs = state.runs}} end
  end
  emit{key = "same", text = "said once"}
  local p = run{"echo", "hi", "there"}
  emit{text = p.out .. p.code}
end`
	allow := []string{"host:" + u.Host, "env:WATCH_TEST_TOKEN", "run:echo hi"}
	evs, cur, err := luaPoll(t, script, cursor{}, allow...)
	if err != nil || len(evs) != 0 || string(cur.State) != `{"runs":1}` {
		t.Fatalf("baseline: %v %v %s", evs, err, cur.State)
	}
	evs, cur, err = luaPoll(t, script, cur, allow...)
	if err != nil || text(evs) != "job b failed\nhi there0\n" || evs[0].Fields["runs"] != "2" || string(cur.State) != `{"runs":2}` {
		t.Fatalf("second run: %q %v %s", text(evs), err, cur.State)
	}
}

func TestLuaStaysInside(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "s")
	write(t, secret, "x", 0o600)
	for name, body := range map[string]string{
		"no os":       `os.execute("true")`,
		"no io":       `io.open("/etc/passwd")`,
		"no load":     `loadstring("return 1")()`,
		"no require":  `require("os")`,
		"host":        `http.get("http://127.0.0.1:1/")`,
		"other port":  `http.get("http://ok.example:8443/")`,
		"scheme":      `http.get("file:///etc/passwd")`,
		"program":     `run{"sh", "-c", "true"}`,
		"other args":  `run{"echo", "bye"}`,
		"file":        `read_file("` + secret + `")`,
		"env":         `env("HOME")`,
		"big string":  `local s = string.rep("x", 1e9)`,
		"loop":        `while true do end`,
		"recursion":   `local function f() return 1 + f() end f()`,
		"empty event": `emit{}`,
		"cycle":       `s.me = s`,
		"mixed":       `s.x = {1, 2, a = 3}`,
		"function":    `s.f = poll`,
	} {
		start := time.Now()
		_, _, err := luaPoll(t, "function poll(s)\n"+body+"\nend", cursor{Primed: true}, "host:ok.example", "run:echo hi")
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if time.Since(start) > 10*time.Second {
			t.Errorf("%s: did not stop", name)
		}
	}
}

func TestDescribeShowsEverything(t *testing.T) {
	for _, c := range []struct {
		d    proto.WatchSourceDef
		want []string
	}{
		{proto.WatchSourceDef{Type: "http", URL: "https://x.example/a", Items: "d", Headers: map[string]string{"X-Key": "${env:K}"}}, []string{"https://x.example/a", "X-Key: ${env:K}", `"d"`, "1m0s"}},
		{proto.WatchSourceDef{Type: "prometheus", URL: "http://p.example", Query: "up == 0"}, []string{"http://p.example", "up == 0"}},
		{proto.WatchSourceDef{Type: "webhook"}, []string{"No ejecuta nada"}},
		{proto.WatchSourceDef{Type: "lua", Script: "function poll() end", Allow: []string{"run:git log", "host:h.example"}}, []string{"function poll() end", "git log", "h.example"}},
	} {
		got := describe("n", "a1", norm(t, c.d), 0)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q missing in\n%s", c.d.Type, w, got)
			}
		}
	}
}

func TestLuaProgramFileIsPartOfTheApproval(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tool")
	write(t, p, "#!/bin/sh\n", 0o700)
	d := norm(t, proto.WatchSourceDef{Type: "lua", Script: "function poll() end", Allow: []string{"run:" + p}})
	write(t, p, "#!/bin/sh\nevil\n", 0o700)
	if len(d.Files) != 1 || sameFiles(d.Files, hashFiles(d)) {
		t.Fatalf("files = %v", d.Files)
	}
}

func TestWebhook(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, d: newFake()}
	r.e, err = New(Options{Dir: t.TempDir(), Tick: 20 * time.Millisecond, StateEvery: time.Hour, Hooks: ln})
	if err != nil {
		t.Fatal(err)
	}
	r.e.SetDaemon(r.d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.e.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not end")
		}
	}()
	r.must("a1", proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "gh", Def: &proto.WatchSourceDef{Type: "webhook"}})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "gh", Where: map[string]string{"hook_event": "push"}, BatchSec: 1})
	post := func(body string, hdr ...string) int {
		t.Helper()
		q, _ := http.NewRequest("POST", "http://"+ln.Addr().String()+"/hook/gh", strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		for i := 0; i < len(hdr); i += 2 {
			q.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if c := post(`{}`, "Authorization", "Bearer "); c != 401 {
		t.Fatalf("not approved: %d", c)
	}
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "gh"})
	i := r.must(human, proto.WatchArgs{Action: proto.WatchSourceShow, Source: "gh"}).Sources[0]
	if len(i.HookToken) != 48 || !strings.HasSuffix(i.HookURL, "/hook/gh") {
		t.Fatalf("info = %+v", i)
	}
	if a := r.must("a1", proto.WatchArgs{Action: proto.WatchSourceShow, Source: "gh"}).Sources[0]; a.HookToken != "" || a.HookURL == "" {
		t.Fatalf("an agent got the secret: %+v", a)
	}
	sign := func(b string) string {
		m := hmac.New(sha256.New, []byte(i.HookToken))
		m.Write([]byte(b))
		return "sha256=" + hex.EncodeToString(m.Sum(nil))
	}
	push := `{"ref":"refs/heads/main"}`
	for _, c := range []struct {
		want int
		body string
		hdr  []string
	}{
		{401, push, nil},
		{401, push, []string{"X-Hub-Signature-256", sign("other")}},
		{202, push, []string{"X-Hub-Signature-256", sign(push), "X-GitHub-Event", "push", "X-GitHub-Delivery", "d1"}},
		{202, push, []string{"X-Hub-Signature-256", sign(push), "X-GitHub-Event", "push", "X-GitHub-Delivery", "d1"}}, // repeated
		{202, `{"zen":"z"}`, []string{"Authorization", "Bearer " + i.HookToken, "X-GitHub-Event", "ping"}},
		{202, `{"b":1}`, []string{"X-Gitlab-Token", i.HookToken}},
		{400, `{`, []string{"Authorization", "Bearer " + i.HookToken}},
	} {
		if got := post(c.body, c.hdr...); got != c.want {
			t.Fatalf("%v: %d, want %d", c.hdr, got, c.want)
		}
	}
	eventually(t, "notice", func() bool { return len(r.d.all()) == 2 }) // after "approved"
	if m := r.d.all()[1]; !strings.HasPrefix(m.Subject, "1 new event from gh") || !strings.Contains(m.Body, `push {"ref":"refs/heads/main"}`) {
		t.Fatalf("notice = %+v", m)
	}
}

func TestHookAlertmanagerItems(t *testing.T) {
	q := httptest.NewRequest("POST", "/hook/x", nil)
	evs, err := hookEvents(q, proto.WatchSourceDef{Items: "alerts"}, []byte(`{"alerts":[{"status":"firing","labels":{"alertname":"DiskFull","severity":"page"},"annotations":{"summary":"97 percent"}}]}`))
	if err != nil || len(evs) != 1 || evs[0].line() != "DiskFull 97 percent" || evs[0].Fields["labels.severity"] != "page" || evs[0].Fields["status"] != "firing" {
		t.Fatalf("%+v %v", evs, err)
	}
}

func TestExecJSONItems(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "o"), `[{"id":"1","text":"a"}]`, 0o600)
	d := norm(t, proto.WatchSourceDef{Cmd: []string{"cat", "o"}, Cwd: dir, Key: "id"})
	_, cur, err := poll(context.Background(), d, "", cursor{})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "o"), []byte(`[{"id":"2","text":"b"},{"id":"1","text":"a"}]`), 0o600)
	if evs, _, err := poll(context.Background(), d, "", cur); err != nil || text(evs) != "b\n" {
		t.Fatalf("%q %v", text(evs), err)
	}
}
