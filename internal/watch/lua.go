package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"

	"github.com/digiogithub/agentd/internal/proto"
)

const (
	maxAllow     = 30
	maxLuaEvents = 1000
	maxLuaState  = 64 << 10
	maxLuaString = 8 << 20
)

func checkLua(def proto.WatchSourceDef) error {
	if strings.TrimSpace(def.Script) == "" {
		return invalid("lua needs a script")
	}
	chunk, err := parse.Parse(strings.NewReader(def.Script), "script")
	if err == nil {
		_, err = lua.Compile(chunk, "script")
	}
	if err != nil {
		return invalid("%v", err)
	}
	if len(def.Allow) > maxAllow {
		return invalid("at most %d allow entries", maxAllow)
	}
	for _, a := range def.Allow {
		k, v, _ := strings.Cut(a, ":")
		ok := v != "" && v == strings.TrimSpace(v)
		switch k {
		case "host":
			u, err := url.Parse("http://" + v)
			ok = ok && err == nil && u.Host == v && u.Hostname() != "" && !strings.ContainsAny(v, "*/@")
		case "run":
			// A bare name (PATH) or an absolute path: never relative to a directory.
			argv := strings.Fields(v)
			ok = ok && (!strings.Contains(argv[0], "/") || filepath.IsAbs(expandHome(argv[0])))
		case "file", "env":
			ok = ok && checkRef(a) == nil
		default:
			ok = false
		}
		if !ok {
			return invalid("bad allow %q (host:NAME[:PORT], run:PROGRAM [ARG...], file:/PATH, env:NAME)", a)
		}
	}
	return nil
}

// luaRun is one run of a script: a new state each time, no file, process or
// network access but through the functions below, which check Allow.
type luaRun struct {
	ctx  context.Context
	def  proto.WatchSourceDef
	log  *slog.Logger
	evs  []Event
	null *lua.LUserData
}

// pollLua runs the script's poll(state) once. The script emits events; those
// with a key already emitted are dropped. state is kept between runs.
func pollLua(ctx context.Context, log *slog.Logger, def proto.WatchSourceDef, cur cursor) ([]Event, cursor, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	L := lua.NewState(lua.Options{SkipOpenLibs: true, CallStackSize: 200, RegistrySize: 4 << 10, RegistryMaxSize: 256 << 10})
	defer L.Close()
	L.SetContext(ctx)
	r := &luaRun{ctx: ctx, def: def, log: log, null: L.NewUserData()}
	r.open(L)
	state := L.NewTable()
	if len(cur.State) > 0 {
		v, err := decodeJSON(cur.State)
		if err != nil {
			return nil, cur, err
		}
		if t, ok := r.toLua(L, v).(*lua.LTable); ok {
			state = t
		}
	}
	err := L.DoString(def.Script)
	if err == nil {
		f, ok := L.GetGlobal("poll").(*lua.LFunction)
		if !ok {
			return nil, cur, errors.New("the script defines no function poll(state)")
		}
		err = L.CallByParam(lua.P{Fn: f, Protect: true}, state)
	}
	if ctx.Err() != nil {
		return nil, cur, fmt.Errorf("timed out or stopped after %ds", def.TimeoutSec)
	}
	if err != nil {
		var ae *lua.ApiError
		if errors.As(err, &ae) && ae.Object != nil && ae.Object != lua.LNil {
			err = errors.New(ae.Object.String()) // without the stack
		}
		return nil, cur, err
	}
	v, err := r.fromLua(state, 0)
	if err != nil {
		return nil, cur, fmt.Errorf("state: %w", err)
	}
	next := cursor{Primed: true}
	if next.State, err = json.Marshal(v); err != nil {
		return nil, cur, fmt.Errorf("state: %w", err)
	}
	if len(next.State) > maxLuaState {
		return nil, cur, fmt.Errorf("state larger than %d bytes", maxLuaState)
	}
	had := map[string]bool{}
	for _, k := range cur.Seen {
		had[k] = true
	}
	next.Seen = slices.Clone(cur.Seen)
	var out []Event
	for _, ev := range r.evs {
		if ev.Key != "" {
			k := hash(ev.Key)
			if had[k] {
				continue
			}
			had[k] = true
			next.Seen = append(next.Seen, k)
		}
		out = append(out, ev)
	}
	if n := len(next.Seen) - maxSeen; n > 0 {
		next.Seen = next.Seen[n:]
	}
	if !cur.Primed {
		out = nil // the first run is the baseline
	}
	return out, next, nil
}

func (r *luaRun) open(L *lua.LState) {
	for _, l := range []struct {
		name string
		open lua.LGFunction
	}{{lua.BaseLibName, lua.OpenBase}, {lua.TabLibName, lua.OpenTable}, {lua.StringLibName, lua.OpenString}, {lua.MathLibName, lua.OpenMath}} {
		L.Push(L.NewFunction(l.open))
		L.Push(lua.LString(l.name))
		L.Call(1, 0)
	}
	for _, n := range []string{"dofile", "loadfile", "load", "loadstring", "require", "module", "collectgarbage", "newproxy", "print", "_printregs"} {
		L.SetGlobal(n, lua.LNil)
	}
	str := L.GetGlobal("string").(*lua.LTable)
	str.RawSetString("rep", L.NewFunction(func(L *lua.LState) int {
		s, n := L.CheckString(1), L.CheckInt(2)
		if n > 0 && len(s) > maxLuaString/n {
			L.RaiseError("string.rep: result too large")
		}
		L.Push(lua.LString(strings.Repeat(s, max(n, 0))))
		return 1
	}))
	table := func(name string, fns map[string]lua.LGFunction) *lua.LTable {
		t := L.SetFuncs(L.NewTable(), fns)
		L.SetGlobal(name, t)
		return t
	}
	table("http", map[string]lua.LGFunction{"get": r.httpGet})
	table("json", map[string]lua.LGFunction{"decode": r.jsonDecode, "encode": r.jsonEncode}).RawSetString("null", r.null)
	for n, f := range map[string]lua.LGFunction{"emit": r.emit, "run": r.run, "read_file": r.readFile, "env": r.env, "log": r.logf,
		"now": func(L *lua.LState) int { L.Push(lua.LNumber(time.Now().Unix())); return 1 }} {
		L.SetGlobal(n, L.NewFunction(f))
	}
}

func (r *luaRun) emit(L *lua.LState) int {
	t := L.CheckTable(1)
	if len(r.evs) >= maxLuaEvents {
		L.RaiseError("more than %d events in one run", maxLuaEvents)
	}
	s := func(k string) string {
		if v := t.RawGetString(k); v.Type() == lua.LTString || v.Type() == lua.LTNumber {
			return strings.ToValidUTF8(v.String(), "\uFFFD")
		}
		return ""
	}
	ev := Event{Time: time.Now(), Key: s("key"), Title: clip(s("title"), 200), Text: clip(s("text"), maxText), Link: clip(s("link"), 500), Fields: map[string]string{}}
	if f, ok := t.RawGetString("fields").(*lua.LTable); ok {
		f.ForEach(func(k, v lua.LValue) {
			if len(ev.Fields) < 40 && v != lua.LNil && v.Type() != lua.LTTable && v.Type() != lua.LTUserData {
				ev.Fields[clip(k.String(), 100)] = clip(strings.ToValidUTF8(v.String(), "\uFFFD"), 200)
			}
		})
	}
	if ev.Title == "" && ev.Text == "" {
		L.RaiseError("emit: a title or a text is required")
	}
	r.evs = append(r.evs, ev)
	return 0
}

func (r *luaRun) httpGet(L *lua.LState) int {
	raw := L.CheckString(1)
	hdr := map[string]string{}
	if o := L.OptTable(2, nil); o != nil {
		if h, ok := o.RawGetString("headers").(*lua.LTable); ok {
			h.ForEach(func(k, v lua.LValue) { hdr[k.String()] = v.String() })
		}
	}
	res, err := get(r.ctx, raw, hdr, maxOutput, func(u *url.URL) bool {
		for _, a := range r.def.Allow {
			h, ok := strings.CutPrefix(a, "host:")
			if !ok {
				continue
			}
			p, _ := url.Parse("//" + h)
			if p == nil || !strings.EqualFold(p.Hostname(), u.Hostname()) {
				continue
			}
			if p.Port() == "" && (u.Port() == "" || u.Port() == "80" || u.Port() == "443") || p.Port() != "" && hostPort(u) == strings.ToLower(p.Hostname())+":"+p.Port() {
				return true
			}
		}
		return false
	})
	if err != nil {
		L.RaiseError("http.get: %s", err.Error())
	}
	t, ht := L.NewTable(), L.NewTable()
	for k := range res.header {
		ht.RawSetString(strings.ToLower(k), lua.LString(res.header.Get(k)))
	}
	t.RawSetString("status", lua.LNumber(res.status))
	t.RawSetString("body", lua.LString(res.body))
	t.RawSetString("headers", ht)
	L.Push(t)
	return 1
}

// run executes a program: the argv must start with an allowed one.
func (r *luaRun) run(L *lua.LState) int {
	t := L.CheckTable(1)
	var argv []string
	for i := 1; i <= t.Len(); i++ {
		argv = append(argv, t.RawGetInt(i).String())
	}
	ok := false
	for _, a := range r.def.Allow {
		if p, is := strings.CutPrefix(a, "run:"); is {
			want := strings.Fields(p)
			ok = ok || len(argv) >= len(want) && slices.Equal(argv[:len(want)], want)
		}
	}
	if !ok {
		L.RaiseError("run: %s is not allowed", clip(quoteArgv(argv), 200))
	}
	out, errOut, code, cut, err := runOnce(r.ctx, proto.WatchSourceDef{Cmd: argv, Cwd: "/"}, "")
	if err == nil && cut {
		err = fmt.Errorf("output larger than %d bytes", maxOutput)
	}
	if err != nil {
		L.RaiseError("run: %s", err.Error())
	}
	res := L.NewTable()
	res.RawSetString("code", lua.LNumber(code))
	res.RawSetString("out", lua.LString(out))
	res.RawSetString("err", lua.LString(errOut))
	L.Push(res)
	return 1
}

func (r *luaRun) ref(L *lua.LState, kind string) int {
	ref := kind + ":" + L.CheckString(1)
	if !slices.Contains(r.def.Allow, ref) {
		L.RaiseError("%s is not allowed", clip(ref, 200))
	}
	s, err := readRef(ref, maxOutput)
	if err != nil {
		L.RaiseError("%s", err.Error())
	}
	L.Push(lua.LString(s))
	return 1
}

func (r *luaRun) readFile(L *lua.LState) int { return r.ref(L, "file") }
func (r *luaRun) env(L *lua.LState) int      { return r.ref(L, "env") }

func (r *luaRun) logf(L *lua.LState) int {
	r.log.Debug("lua", "msg", clip(L.CheckString(1), 500))
	return 0
}

func (r *luaRun) jsonDecode(L *lua.LState) int {
	v, err := decodeJSON([]byte(L.CheckString(1)))
	if err != nil {
		L.RaiseError("json.decode: %s", err.Error())
	}
	L.Push(r.toLua(L, v))
	return 1
}

func (r *luaRun) jsonEncode(L *lua.LState) int {
	v, err := r.fromLua(L.CheckAny(1), 0)
	var b []byte
	if err == nil {
		b, err = json.Marshal(v)
	}
	if err != nil {
		L.RaiseError("json.encode: %s", err.Error())
	}
	L.Push(lua.LString(b))
	return 1
}

// toLua converts decoded JSON. An integer a Lua number cannot hold exactly
// becomes a string; null is json.null in an array and absent in an object.
func (r *luaRun) toLua(L *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case string:
		return lua.LString(x)
	case bool:
		return lua.LBool(x)
	case json.Number:
		f, err := x.Float64()
		if err != nil || !strings.ContainsAny(x.String(), ".eE") && (f > 1<<53 || f < -(1<<53)) {
			return lua.LString(x.String())
		}
		return lua.LNumber(f)
	case []any:
		t := L.CreateTable(len(x), 0)
		for i, c := range x {
			t.RawSetInt(i+1, r.toLua(L, c))
		}
		return t
	case map[string]any:
		t := L.CreateTable(0, len(x))
		for k, c := range x {
			if c != nil {
				t.RawSetString(k, r.toLua(L, c))
			}
		}
		return t
	}
	return r.null
}

func (r *luaRun) fromLua(v lua.LValue, depth int) (any, error) {
	if depth > 50 {
		return nil, errors.New("table nested too deep (or in itself)")
	}
	switch x := v.(type) {
	case lua.LString:
		return string(x), nil
	case lua.LNumber:
		return float64(x), nil
	case lua.LBool:
		return bool(x), nil
	case *lua.LUserData:
		if x == r.null {
			return nil, nil
		}
	case *lua.LTable:
		if n := x.Len(); n > 0 {
			out := make([]any, 0, n)
			keys := 0
			x.ForEach(func(_, _ lua.LValue) { keys++ })
			if keys != n {
				return nil, errors.New("a table mixes a list and named keys")
			}
			for i := 1; i <= n; i++ {
				c, err := r.fromLua(x.RawGetInt(i), depth+1)
				if err != nil {
					return nil, err
				}
				out = append(out, c)
			}
			return out, nil
		}
		out := map[string]any{}
		var err error
		x.ForEach(func(k, c lua.LValue) {
			var y any
			if err == nil {
				if y, err = r.fromLua(c, depth+1); err == nil {
					out[k.String()] = y
				}
			}
		})
		return out, err
	}
	if v == lua.LNil {
		return nil, nil
	}
	return nil, fmt.Errorf("a %s cannot be stored", v.Type())
}
