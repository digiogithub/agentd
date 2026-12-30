package watch

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

func invalid(f string, a ...any) error { return proto.Errorf(proto.CodeInvalid, "source: "+f, a...) }

// normalize validates def and fills its defaults and file hashes. A field its
// type does not use is an error: what the human approves shows every field.
func normalize(def proto.WatchSourceDef) (proto.WatchSourceDef, error) {
	if def.Type == "" {
		def.Type = proto.WatchTypeExec
	}
	def.Files = nil
	used := proto.WatchSourceDef{Type: def.Type, EverySec: def.EverySec, TimeoutSec: def.TimeoutSec}
	var err error
	switch def.Type {
	case proto.WatchTypeExec:
		used.Cmd, used.Script, used.Cwd, used.Stream, used.Emit, used.Items, used.Key = def.Cmd, def.Script, def.Cwd, def.Stream, def.Emit, def.Items, def.Key
		err = checkExec(def)
	case proto.WatchTypeHTTP:
		used.URL, used.Headers, used.Emit, used.Items, used.Key = def.URL, def.Headers, def.Emit, def.Items, def.Key
		err = checkURL(def.URL, def.Headers)
	case proto.WatchTypePrometheus:
		used.URL, used.Headers, used.Query = def.URL, def.Headers, def.Query
		if err = checkURL(def.URL, def.Headers); err == nil && (strings.TrimSpace(def.Query) == "" || len(def.Query) > 4000) {
			err = invalid("prometheus needs a query (at most 4000 bytes)")
		}
	case proto.WatchTypeWebhook:
		used.Items, used.Format, used.Secret, used.EverySec, used.TimeoutSec = def.Items, def.Format, def.Secret, 0, 0
		err = checkHook(def)
	case proto.WatchTypeLua:
		used.Script, used.Allow = def.Script, def.Allow
		err = checkLua(def)
	case proto.WatchTypeExt:
		if err = extDef(&def); err == nil {
			used.Ext, used.Options = def.Ext, def.Options
		}
	default:
		err = invalid("unknown type %q (exec, http, prometheus, webhook, lua, ext)", def.Type)
	}
	if err != nil {
		return def, err
	}
	if !reflect.DeepEqual(used, def) {
		return def, invalid("it has fields that type %s does not use", def.Type)
	}
	if len(def.Script) > maxScript {
		return def, invalid("script larger than %d bytes", maxScript)
	}
	if err := emitDefault(&def); err != nil {
		return def, err
	}
	switch {
	case def.Type == proto.WatchTypeWebhook:
	case def.Stream:
		if def.Emit != proto.WatchEmitLines && def.Emit != proto.WatchEmitJSONL {
			return def, invalid("a stream emits lines or jsonl")
		}
		def.EverySec, def.TimeoutSec = 0, 0
	default:
		if def.EverySec == 0 {
			def.EverySec = int(DefaultEvery / time.Second)
		}
		if def.TimeoutSec == 0 {
			def.TimeoutSec = int(DefaultTimeout / time.Second)
		}
		if time.Duration(def.EverySec)*time.Second < MinEvery || def.EverySec > 7*86400 {
			return def, invalid("every must be between %s and 7 days", MinEvery)
		}
		if def.TimeoutSec < 1 || time.Duration(def.TimeoutSec)*time.Second > MaxTimeout {
			return def, invalid("timeout must be between 1s and %s", MaxTimeout)
		}
	}
	def.Files = hashFiles(def)
	return def, nil
}

// emitDefault checks Emit against the type and fills its default.
func emitDefault(def *proto.WatchSourceDef) error {
	var ok []string // the first is the default
	switch def.Type {
	case proto.WatchTypeExec:
		ok = []string{proto.WatchEmitLines, proto.WatchEmitJSONL, proto.WatchEmitJSON, proto.WatchEmitChange, proto.WatchEmitExit}
	case proto.WatchTypeHTTP:
		ok = []string{proto.WatchEmitChange, proto.WatchEmitLines, proto.WatchEmitJSONL, proto.WatchEmitJSON, proto.WatchEmitStatus}
	default:
		return nil
	}
	if def.Emit == "" {
		def.Emit = ok[0]
		if def.Items != "" || def.Key != "" {
			def.Emit = proto.WatchEmitJSON
		}
	}
	if !slices.Contains(ok, def.Emit) {
		return invalid("%s emits %s, not %q", def.Type, strings.Join(ok, ", "), def.Emit)
	}
	if def.Emit != proto.WatchEmitJSON && (def.Items != "" || def.Key != "") {
		return invalid("items and key need emit json")
	}
	return nil
}

func checkHook(def proto.WatchSourceDef) error {
	if def.Secret != "" {
		if m := secretRe.FindString(def.Secret); m != def.Secret {
			return invalid("write the webhook secret as ${env:NAME} or ${file:PATH}, it is stored and shown")
		}
		if err := checkRef(def.Secret[2 : len(def.Secret)-1]); err != nil {
			return invalid("webhook secret: %v", err)
		}
	}
	switch def.Format {
	case "":
	case proto.WatchFormatWhatsApp:
		if def.Secret == "" || def.Items != "" {
			return invalid("format whatsapp needs secret (the app secret of Meta) and takes no items")
		}
	default:
		return invalid("unknown webhook format %q (whatsapp)", clip(def.Format, 50))
	}
	return nil
}

func checkExec(def proto.WatchSourceDef) error {
	if len(def.Cmd) == 0 || strings.TrimSpace(def.Cmd[0]) == "" {
		return invalid("a command is required")
	}
	if !filepath.IsAbs(def.Cwd) {
		return invalid("cwd must be an absolute path")
	}
	if fi, err := os.Stat(def.Cwd); err != nil || !fi.IsDir() {
		return invalid("cwd %s is not a directory", def.Cwd)
	}
	return nil
}

var (
	headerRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	sensitiveRe = regexp.MustCompile(`(?i)auth|token|key|secret|cookie|pass`)
	envRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func checkURL(raw string, headers map[string]string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return invalid("url must be http:// or https:// with a host")
	}
	if u.User != nil {
		return invalid("no user or password in the url: use a header with ${env:NAME} or ${file:PATH}")
	}
	if len(headers) > 20 {
		return invalid("at most 20 headers")
	}
	for k, v := range headers {
		if !headerRe.MatchString(k) || strings.EqualFold(k, "host") || len(v) > 2000 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return invalid("bad header %q", k)
		}
		if sensitiveRe.MatchString(k) && !strings.Contains(v, "${") {
			return invalid("header %s looks secret: write it as ${env:NAME} or ${file:PATH}, it is stored and shown", k)
		}
		if _, err := expandSecrets(v, func(string) (string, error) { return "", nil }); err != nil {
			return invalid("header %s: %v", k, err)
		}
	}
	return nil
}

var secretRe = regexp.MustCompile(`\$\{([^}]*)\}`)

// expandSecrets replaces ${env:NAME} and ${file:PATH} in s.
func expandSecrets(s string, get func(ref string) (string, error)) (string, error) {
	var first error
	out := secretRe.ReplaceAllStringFunc(s, func(m string) string {
		ref := m[2 : len(m)-1]
		err := checkRef(ref)
		var v string
		if err == nil {
			v, err = get(ref)
		}
		if err != nil && first == nil {
			first = err
		}
		return v
	})
	return out, first
}

// checkRef validates env:NAME and file:PATH.
func checkRef(ref string) error {
	if n, ok := strings.CutPrefix(ref, "env:"); ok && envRe.MatchString(n) && !strings.HasPrefix(n, "AGENTD_") {
		return nil
	}
	if p, ok := strings.CutPrefix(ref, "file:"); ok {
		if p = expandHome(p); filepath.IsAbs(p) && filepath.Clean(p) == p {
			return nil
		}
	}
	return fmt.Errorf("bad reference %q (env:NAME or file:/absolute/path)", ref)
}

// readRef reads env:NAME or file:PATH. Its errors never carry the value.
func readRef(ref string, limit int64) (string, error) {
	if n, ok := strings.CutPrefix(ref, "env:"); ok {
		v, set := os.LookupEnv(n)
		if !set {
			return "", fmt.Errorf("variable %s is not in the environment of agentd-watch", n)
		}
		return v, nil
	}
	p := expandHome(strings.TrimPrefix(ref, "file:"))
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return "", fmt.Errorf("%s is not a regular file of at most %d bytes", p, limit)
	}
	b, err := os.ReadFile(p)
	return string(b), err
}

// askScript is how much of a script an approval question shows. A longer one
// is approved only after a full review (source_approve), never by an answer.
const askScript = 3000

func scriptCut(def proto.WatchSourceDef) bool { return len(visible(def.Script, "\n\t")) > askScript }

// describe is the text a human approves: everything the source may do.
// maxScript cuts the script (0 = whole).
func describe(name, by string, def proto.WatchSourceDef, maxScript int) string {
	var b strings.Builder
	line := func(k, v string) { fmt.Fprintf(&b, "%s: %s\n", k, visible(v, "")) }
	fmt.Fprintf(&b, "%s quiere crear la fuente «%s».", by, name)
	if def.Type == proto.WatchTypeWebhook {
		if def.Secret == "" {
			b.WriteString(" Recibirá peticiones HTTP firmadas con un secreto propio. No ejecuta nada.\n\n")
		} else {
			b.WriteString(" Recibirá peticiones HTTP firmadas con el secreto del emisor. No ejecuta nada.\n\n")
			line("Secreto", def.Secret)
		}
		if def.Format != "" {
			line("Formato", def.Format)
		}
	} else {
		b.WriteString(" Se ejecutará sin supervisión, con tus permisos, aunque el agente se cierre.\n\n")
	}
	switch def.Type {
	case proto.WatchTypeExec:
		line("Comando", quoteArgv(def.Cmd))
		line("Directorio", def.Cwd)
	case proto.WatchTypeHTTP:
		line("Consulta HTTP", "GET "+def.URL)
	case proto.WatchTypePrometheus:
		line("Servidor Prometheus", def.URL)
		line("Consulta PromQL", def.Query)
	case proto.WatchTypeLua:
		b.WriteString("Script Lua en un entorno cerrado. Solo puede usar:\n")
		if len(def.Allow) == 0 {
			b.WriteString("  (nada fuera del script)\n")
		}
		what := map[string]string{"host": "conectar con", "run": "ejecutar, con cualquier argumento añadido:", "file": "leer el fichero", "env": "leer la variable"}
		for _, a := range def.Allow {
			k, v, _ := strings.Cut(a, ":")
			fmt.Fprintf(&b, "  - %s %s\n", what[k], visible(v, ""))
		}
	}
	if def.Type == proto.WatchTypeExt {
		fmt.Fprintf(&b, "Extensión %s de agentd-watch. Va a:\n", def.Ext)
		for _, a := range extAccess(def) {
			fmt.Fprintf(&b, "  - %s\n", visible(a, ""))
		}
		for _, k := range sortedKeys(def.Options) {
			line("Opción", k+" = "+def.Options[k])
		}
	}
	for _, h := range sortedKeys(def.Headers) {
		line("Cabecera", h+": "+def.Headers[h])
	}
	if def.Items != "" || def.Key != "" {
		line("Elementos JSON", strings.TrimSpace(fmt.Sprintf("lista %q, clave %q", def.Items, def.Key)))
	}
	switch {
	case def.Type == proto.WatchTypeWebhook:
	case def.Stream:
		b.WriteString("Frecuencia: conexión continua\n")
	default:
		fmt.Fprintf(&b, "Frecuencia: cada %s\n", time.Duration(def.EverySec)*time.Second)
	}
	for _, f := range sortedKeys(def.Files) {
		fmt.Fprintf(&b, "Fichero: %s (sha256 %s)\n", visible(f, ""), def.Files[f][:12])
	}
	if def.Script != "" {
		s := visible(def.Script, "\n\t")
		if maxScript > 0 && len(s) > maxScript {
			fmt.Fprintf(&b, "\nEl script tiene %d bytes y aquí solo ves el principio. Para aprobarlo hay que verlo entero: pantalla Suscripciones de la app o agentd watch source approve %s\n", len(s), name)
			s = clip(s, maxScript)
		}
		b.WriteString("\nScript:\n" + s + "\n")
	}
	fmt.Fprintf(&b, "\nHuella: %s. Si cambia algo, se volverá a preguntar.", defHash(def))
	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
