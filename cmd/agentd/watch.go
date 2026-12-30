package main

// agentd watch: subscriptions of agents to data sources. The agentd-watch
// service reads the sources; these commands go through the daemon (op watch).

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/proto"
)

func watchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Subscribe an agent to a data source instead of polling it",
		Long: `The agentd-watch service reads sources by software (a command run every so
often, a command that keeps printing, a URL, a Prometheus query, webhooks, a
Lua script, agentd's own sessions) and leaves a
message in an agent's mailbox when a subscription matches. No model runs until
there is something to look at.

  agentd watch source add api-log --stream -- ssh web1 tail -n0 -F /var/log/api.log
  agentd watch add api-log --match 'ERROR|panic'

A source proposed by an agent runs only after the user approves it; one added
by the user is approved. Start the service: systemctl --user enable --now
agentd-watch (or: agentd-watch serve).`,
	}
	src := &cobra.Command{Use: "source", Short: "Add, approve or remove sources"}
	src.AddCommand(watchSourceAddCmd(), watchSourceShowCmd(), watchDecideCmd(true), watchDecideCmd(false), watchSourceRmCmd())
	cmd.AddCommand(src, watchSourcesCmd(), watchExtsCmd(), watchAddCmd(), watchLsCmd(), watchTestCmd(), watchStatusCmd(),
		watchSubCmd(proto.WatchPause, "Stop a subscription's notices for now"),
		watchSubCmd(proto.WatchResume, "Resume a paused subscription"),
		watchSubCmd(proto.WatchRm, "Remove a subscription"), watchRenewCmd())
	return cmd
}

func watchCall(a proto.WatchArgs) (proto.WatchResult, error) {
	c, err := connect()
	if err != nil {
		return proto.WatchResult{}, err
	}
	defer c.Close()
	return c.Watch(a)
}

func watchSourceAddCmd() *cobra.Command {
	var def proto.WatchSourceDef
	var every, timeout time.Duration
	var script, httpURL, promURL, luaFile string
	var headers, set []string
	var hook bool
	cmd := &cobra.Command{
		Use:   "add NAME [flags] [-- COMMAND [ARG...]]",
		Short: "Add a source, or change one (from an agent: the user must approve it)",
		Example: `  agentd watch source add api-log --stream -- ssh web1 tail -n0 -F /var/log/api.log
  agentd watch source add unread --emit json --key id -- mail-cli list --unread --json
  agentd watch source add site --http https://example.com/health --emit status
  agentd watch source add issues --http https://api.example.com/issues --items data --key id \
      --header 'Authorization: Bearer ${file:~/.config/example/token}'
  agentd watch source add down --prometheus http://127.0.0.1:9090 --query 'up == 0'
  agentd watch source add deploys --webhook
  agentd watch source add chat --ext google-chat --set space=spaces/AAAA --every 1m
  agentd watch source add mail --ext gmail --set 'query=in:inbox from:example.com'
  agentd watch source add queue --lua queue.lua --allow host:api.example.com --allow env:QUEUE_TOKEN`,
		Long: `Add a source. Its type is what you give:

  -- COMMAND        run a command, or follow it with --stream
  --http URL        GET a URL (emit change by default, or lines, jsonl, json, status)
  --prometheus URL  evaluate --query: a series that appears is "firing", one that
                    goes is "resolved" (field event); those firing at the first look count
  --webhook         receive POST /hook/NAME; 'source show NAME' prints the address and
                    the secret (Authorization: Bearer, X-Gitlab-Token or GitHub's
                    signature). Needs [watch] webhook = "127.0.0.1:7479" in config.toml
  --lua FILE        run poll(state) of a Lua script that reaches only what --allow
                    lists: host:NAME[:PORT], run:PROGRAM [ARG...], file:/PATH, env:NAME
  --ext NAME        an extension of agentd-watch with its --set OPTION=VALUE options:
                    discord, gmail, google-chat, imap, outlook, slack,
                    teams, telegram, whatsapp; 'agentd watch exts' explains them

What a command prints, or a URL returns, becomes events:

  --emit lines   each line the previous run did not print (default)
  --emit jsonl   each line is {"key","title","text","fields":{},"link"}
  --emit json    each new element of a JSON array: --items is its dotted path (default:
                 the document), --key the field that identifies one (default: all of it)
  --emit change  the whole output, when it changed
  --emit exit    the exit code, when it changed (start value 0)
  --emit status  the HTTP status, when it changed (start value 200)

The first run is the baseline and notifies nothing (except exit and status). With
--stream the command keeps running and every line is an event. --script FILE
stores the file's content with the source and passes it as COMMAND's last
argument. Do not put secrets in a source, it is stored and shown: in a header
write ${env:NAME} or ${file:PATH}. A command runs with the user's permissions,
without a shell.

A Lua script has string, table, math, now(), log(text), json.decode/encode,
http.get(url, {headers={}}) -> {status, body, headers}, run({"prog", "arg"}) ->
{code, out, err}, read_file(path), env(name) and
emit{key=, title=, text=, link=, fields={}}. A key already emitted is not
emitted again, and the table state is kept between runs.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			def.Cmd = args[1:]
			n := 0
			for _, x := range []struct {
				on  bool
				typ string
			}{{len(def.Cmd) > 0, proto.WatchTypeExec}, {httpURL != "", proto.WatchTypeHTTP}, {promURL != "", proto.WatchTypePrometheus},
				{hook, proto.WatchTypeWebhook}, {luaFile != "", proto.WatchTypeLua},
				{def.Ext != "", proto.WatchTypeExt}} {
				if x.on {
					def.Type = x.typ
					n++
				}
			}
			if n != 1 {
				return errors.New("give one of: -- COMMAND, --http, --prometheus, --webhook, --lua or --ext")
			}
			def.URL = httpURL + promURL
			for _, h := range headers {
				k, v, ok := strings.Cut(h, ":")
				if !ok {
					return fmt.Errorf("header %q is not NAME: VALUE", k)
				}
				if def.Headers == nil {
					def.Headers = map[string]string{}
				}
				def.Headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
			for _, o := range set {
				k, v, ok := strings.Cut(o, "=")
				if !ok {
					return fmt.Errorf("--set %q is not OPTION=VALUE", k)
				}
				if def.Options == nil {
					def.Options = map[string]string{}
				}
				def.Options[k] = v
			}
			if luaFile != "" {
				if script != "" {
					return errors.New("--script goes with a command; --lua already names the script")
				}
				script = luaFile
			}
			def.EverySec, def.TimeoutSec = int(every/time.Second), int(timeout/time.Second)
			if def.Cwd == "" && def.Type == proto.WatchTypeExec {
				def.Cwd, _ = os.Getwd()
			}
			if script != "" {
				b, err := os.ReadFile(script)
				if err != nil {
					return err
				}
				def.Script = string(b)
			}
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchSourceAdd, Source: args[0], Def: &def})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "source %s: %s\n", args[0], r.Note)
			return nil
		},
	}
	f := cmd.Flags()
	f.DurationVar(&every, "every", 0, "how often to run it (default 1m, minimum 5s)")
	f.DurationVar(&timeout, "timeout", 0, "limit of one run (default 30s)")
	f.StringVar(&def.Emit, "emit", "", "lines, jsonl, json, change, exit or status")
	f.BoolVar(&def.Stream, "stream", false, "the command keeps running (restarted when it ends)")
	f.StringVar(&def.Cwd, "cwd", "", "working directory, absolute (default: current)")
	f.StringVar(&httpURL, "http", "", "source type: GET this URL")
	f.StringVar(&promURL, "prometheus", "", "source type: Prometheus server URL")
	f.StringVar(&def.Query, "query", "", "PromQL query (with --prometheus)")
	f.BoolVar(&hook, "webhook", false, "source type: receive webhooks")
	f.StringVar(&def.Format, "format", "", "with --webhook: whatsapp (Cloud API of a WhatsApp Business number)")
	f.StringVar(&def.Secret, "secret", "", "with --webhook: the secret the sender signs with, ${env:NAME} or ${file:PATH}")
	f.StringVar(&luaFile, "lua", "", "source type: Lua script file (its content is stored)")
	f.StringArrayVar(&def.Allow, "allow", nil, "what the Lua script may reach (repeatable)")
	f.StringVar(&def.Ext, "ext", "", "source type: extension name")
	f.StringArrayVar(&set, "set", nil, "extension option OPTION=VALUE (repeatable)")
	f.StringArrayVar(&headers, "header", nil, "request header 'NAME: VALUE' (repeatable)")
	f.StringVar(&def.Items, "items", "", "dotted path of the JSON array")
	f.StringVar(&def.Key, "key", "", "dotted field that identifies a JSON item")
	f.StringVar(&script, "script", "", "file stored with the source and passed as the last argument")
	return cmd
}

func printSource(w io.Writer, s proto.WatchSourceInfo) {
	fmt.Fprintf(w, "source:   %s (%s", s.Name, s.State)
	if s.Update {
		fmt.Fprint(w, ", a change waits for approval: shown here")
	}
	fmt.Fprintf(w, ")\nby:       %s\n", s.ProposedBy)
	d := s.Def
	if d.Type != proto.WatchTypeExec {
		fmt.Fprintf(w, "type:     %s\n", d.Type)
	} else {
		fmt.Fprintf(w, "command:  %q\ncwd:      %q\n", d.Cmd, d.Cwd)
	}
	for _, x := range [][2]string{{"extension", d.Ext}, {"url", d.URL}, {"query", d.Query}, {"items", d.Items}, {"key", d.Key}, {"format", d.Format}, {"signed", d.Secret}} {
		if x[1] != "" {
			fmt.Fprintf(w, "%-9s %q\n", x[0]+":", x[1])
		}
	}
	for k, v := range d.Headers {
		fmt.Fprintf(w, "header:   %s: %q\n", k, v)
	}
	for k, v := range d.Options {
		fmt.Fprintf(w, "option:   %s = %q\n", k, v)
	}
	for _, a := range d.Allow {
		fmt.Fprintf(w, "allow:    %q\n", a)
	}
	if d.Type == proto.WatchTypeWebhook {
		if s.HookURL != "" {
			fmt.Fprintf(w, "address:  %s\n", s.HookURL)
		} else if s.State == "approved" {
			fmt.Fprintln(w, "address:  the listener is off ([watch] webhook in config.toml)")
		}
		if s.HookToken != "" {
			label := "secret:"
			if d.Secret != "" {
				label = "verify:" // the token of the address check; the sender signs with its own secret
			}
			fmt.Fprintf(w, "%-9s %s\n", label, s.HookToken)
		}
	} else if s.Def.Stream {
		fmt.Fprintf(w, "runs:     continuously, emit %s\n", s.Def.Emit)
	} else {
		fmt.Fprintf(w, "runs:     every %s, timeout %ds", time.Duration(d.EverySec)*time.Second, d.TimeoutSec)
		if d.Emit != "" {
			fmt.Fprintf(w, ", emit %s", d.Emit)
		}
		fmt.Fprintln(w)
	}
	for f, h := range s.Def.Files {
		fmt.Fprintf(w, "file:     %q sha256 %s\n", f, h)
	}
	fmt.Fprintf(w, "hash:     %s\n", s.Hash)
	if s.LastError != "" {
		fmt.Fprintf(w, "error:    %q\n", s.LastError)
	}
	if s.Def.Script != "" {
		fmt.Fprintln(w, "script:")
		for l := range strings.Lines(s.Def.Script) {
			q := fmt.Sprintf("%q", strings.TrimRight(l, "\n")) // controls stay visible
			fmt.Fprintf(w, "  %s\n", strings.ReplaceAll(strings.ReplaceAll(q[1:len(q)-1], `\"`, `"`), `\t`, "\t"))
		}
	}
}

func watchSourceShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use: "show NAME", Short: "Show what a source runs and its last error", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchSourceShow, Source: args[0]})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), r.Sources[0])
			}
			printSource(cmd.OutOrStdout(), r.Sources[0])
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func watchDecideCmd(ok bool) *cobra.Command {
	use, short, action := "approve NAME", "Approve a source an agent proposed (shows it and asks)", proto.WatchSourceApprove
	if !ok {
		use, short, action = "reject NAME", "Reject a source an agent proposed", proto.WatchSourceReject
	}
	var yes bool
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		r, err := watchCall(proto.WatchArgs{Action: proto.WatchSourceShow, Source: args[0]})
		if err != nil {
			return err
		}
		if ok && !yes {
			printSource(cmd.OutOrStdout(), r.Sources[0])
			fmt.Fprint(cmd.OutOrStdout(), "\nApprove? [y/N] ")
			l, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(l)); a != "y" && a != "yes" {
				return errors.New("not approved")
			}
		}
		// The hash binds the decision to what was shown.
		_, err = watchCall(proto.WatchArgs{Action: action, Source: args[0], Hash: r.Sources[0].Hash})
		return err
	}}
	if ok {
		cmd.Flags().BoolVar(&yes, "yes", false, "do not ask")
	}
	return cmd
}

func watchSourceRmCmd() *cobra.Command {
	return &cobra.Command{Use: "rm NAME", Short: "Remove a source and its subscriptions", Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			_, err := watchCall(proto.WatchArgs{Action: proto.WatchSourceRm, Source: args[0]})
			return err
		}}
}

func watchSourcesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use: "sources", Short: "List the sources", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchSources})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), r.Sources)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "SOURCE\tSTATE\tSUBS\tEVENTS\tLAST RUN\tREADS")
			for _, s := range r.Sources {
				st, what := s.State, strings.Join(s.Def.Cmd, " ")
				switch {
				case s.Down:
					st = "down"
				case s.State == "approved" && s.Running:
					st = "running"
				}
				if s.Update {
					st += "*"
				}
				switch s.Def.Type {
				case proto.WatchTypeExec:
				case proto.WatchTypeHTTP, proto.WatchTypePrometheus:
					what = strings.TrimSpace(s.Def.Type + " " + s.Def.URL + " " + s.Def.Query)
				case proto.WatchTypeLua:
					what = "lua " + strings.Join(s.Def.Allow, " ")
				case proto.WatchTypeExt:
					what = "extension " + s.Def.Ext
				case proto.WatchTypeWebhook:
					what = "webhook"
				default:
					what = "sessions: status, exited, removed, blocked, quiet"
				}
				fmt.Fprintf(w, "%s\t%s\t%d\t%d\t%s\t%s\n", s.Name, st, s.Subs, s.Events, ago(s.LastRun), oneLine(what, 60))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func watchExtsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use: "exts", Short: "List the extensions of the running agentd-watch and their options", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchExts})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), r.Exts)
			}
			w := cmd.OutOrStdout()
			for _, x := range r.Exts {
				fmt.Fprintf(w, "%s: %s\n", x.Name, x.Summary)
				for _, o := range x.Options {
					l := o.Help
					if o.Default != "" {
						l += fmt.Sprintf(" (default %q)", o.Default)
					}
					if o.Required {
						l += " (required)"
					}
					if o.Secret {
						l += " (secret: ${env:NAME} or ${file:PATH})"
					}
					fmt.Fprintf(w, "  %-10s %s\n", o.Name, strings.TrimSpace(l))
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func watchFilterFlags(cmd *cobra.Command, a *proto.WatchArgs) {
	f := cmd.Flags()
	f.StringVar(&a.Match, "match", "", "regular expression (RE2) an event must match (default: every event)")
	f.StringVar(&a.Exclude, "exclude", "", "regular expression that discards an event")
	f.StringToStringVar(&a.Where, "where", nil, "FIELD=GLOB conditions, all required (e.g. event=exited,session=api*)")
}

func watchAddCmd() *cobra.Command {
	var a proto.WatchArgs
	var batch time.Duration
	var ttl string
	cmd := &cobra.Command{
		Use:   "add SOURCE [--match RE] [--where FIELD=GLOB]",
		Short: "Subscribe this session (or --session) to a source",
		Long: `Subscribe to a source. Matching events are grouped and arrive as one mailbox
message; read it with 'agentd read ID'. The built-in source "agentd" reports
other sessions: fields session, event (started, status, exited, removed,
blocked, quiet), status, minutes. Example:

  agentd watch add agentd --where session=codex@webapp,event=exited`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Action, a.Source, a.BatchSec = proto.WatchAdd, args[0], int(batch/time.Second)
			d, err := parseTTL(ttl)
			if err != nil {
				return err
			}
			a.TTLSec = int64(d / time.Second)
			r, err := watchCall(a)
			if err != nil {
				return err
			}
			s := r.Subs[0]
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s subscribed to %s until %s\n", s.ID, s.Session, s.Source, s.ExpiresAt.Local().Format("2006-01-02 15:04"))
			if s.Reason != "" {
				fmt.Fprintln(cmd.OutOrStdout(), s.Reason)
			}
			return nil
		},
	}
	watchFilterFlags(cmd, &a)
	f := cmd.Flags()
	f.StringVar(&a.Session, "session", "", "session to subscribe (default: the calling session)")
	f.DurationVar(&batch, "batch", 0, "wait this long to group events (default 15s)")
	f.IntVar(&a.MaxPerHour, "max-per-hour", 0, "wake the agent at most this many times an hour (default 6)")
	f.StringVar(&ttl, "ttl", "", "how long it lasts, e.g. 12h or 30d (default 7d)")
	f.BoolVar(&a.Once, "once", false, "end after the first match")
	return cmd
}

// parseTTL reads a Go duration or whole days ("30d"); "" = 0.
func parseTTL(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		var d int
		if _, err := fmt.Sscanf(n+" ", "%d ", &d); err != nil || fmt.Sprint(d) != n {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

func watchLsCmd() *cobra.Command {
	var asJSON bool
	var sess string
	cmd := &cobra.Command{
		Use: "ls", Short: "List subscriptions (a session sees its own)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchLs, Session: sess})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), r.Subs)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSESSION\tSOURCE\tFILTER\tSTATE\tMATCHED\tUNREAD\tEXPIRES")
			for _, s := range r.Subs {
				st := s.State
				if s.Reason != "" {
					st += " (" + s.Reason + ")"
				}
				fl := s.Match
				if s.Exclude != "" {
					fl += " !" + s.Exclude
				}
				for k, v := range s.Where {
					fl += " " + k + "=" + v
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\n", s.ID, s.Session, s.Source, oneLine(fl, 40), st, s.Matched, s.Unread,
					humanDuration(time.Until(s.ExpiresAt)))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().StringVar(&sess, "session", "", "only this session's")
	return cmd
}

func watchSubCmd(action, short string) *cobra.Command {
	return &cobra.Command{Use: action + " ID", Short: short, Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		_, err := watchCall(proto.WatchArgs{Action: action, ID: args[0]})
		return err
	}}
}

func watchRenewCmd() *cobra.Command {
	var ttl string
	cmd := &cobra.Command{Use: "renew ID", Short: "Extend a subscription", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, args []string) error {
		d, err := parseTTL(ttl)
		if err != nil {
			return err
		}
		_, err = watchCall(proto.WatchArgs{Action: proto.WatchRenew, ID: args[0], TTLSec: int64(d / time.Second)})
		return err
	}}
	cmd.Flags().StringVar(&ttl, "ttl", "", "from now, e.g. 12h or 30d (default 7d)")
	return cmd
}

func watchTestCmd() *cobra.Command {
	var a proto.WatchArgs
	cmd := &cobra.Command{
		Use: "test SOURCE [--match RE]", Short: "Try a filter on what the source read (or on one run now)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Action, a.Source = proto.WatchTest, args[0]
			r, err := watchCall(a)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d of %d events match (%s)\n", r.Matched, r.Seen, r.Note)
			for _, s := range r.Samples {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", oneLine(s, 200))
			}
			return nil
		},
	}
	watchFilterFlags(cmd, &a)
	return cmd
}

func watchStatusCmd() *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Tell whether the agentd-watch service is running", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := watchCall(proto.WatchArgs{Action: proto.WatchStatus})
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "agentd-watch", r.Version, "is running")
			if r.Webhook != "" {
				fmt.Fprintln(cmd.OutOrStdout(), "webhooks:", r.Webhook+"/hook/SOURCE")
			}
			return nil
		}}
}
