package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/spf13/cobra"
)

func chatCmd() *cobra.Command {
	var (
		asJSON bool
		limit  int
	)
	cmd := &cobra.Command{
		Use:   "chat [NAME]",
		Short: "Print a session's conversation as chat entries",
		Long: `Print a session's conversation as chat entries: user prompts, agent prose,
reasoning, tool calls with their output, status notes. For claude and codex
sessions the daemon reads the harness's own transcript file when it can find
it (source "transcript"), and appends what the screen shows beyond it (marked
live); otherwise entries come from the screen (source "screen").

NAME defaults to $AGENTD_ID, or to the only session when there is just one.
Same visibility rules as 'agentd view'.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			name := os.Getenv(daemon.EnvID)
			if len(args) == 1 {
				name = args[0]
			}
			if name == "" {
				ss, err := c.Ls()
				if err != nil {
					return err
				}
				if len(ss) != 1 {
					return fmt.Errorf("chat: %d sessions; give a NAME", len(ss))
				}
				name = ss[0].Name
			}
			r, err := c.Chat(proto.ChatArgs{Name: name, Limit: limit})
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(os.Stdout, r)
			}
			src := r.Source
			if r.Format != "" {
				src += " (" + r.Format + ")"
			}
			fmt.Printf("[%s · %s · %s]\n", r.Name, src, r.Status)
			for _, it := range r.Items {
				fmt.Print(chatText(it))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&asJSON, "json", false, "JSON output")
	f.IntVarP(&limit, "limit", "n", 0, "newest N entries (default 500)")
	return cmd
}

// chatText renders one entry for the terminal.
func chatText(it proto.ChatItem) string {
	live := ""
	if it.Live {
		live = " (live)"
	}
	indent := func(s string) string {
		if s == "" {
			return ""
		}
		return "    " + strings.ReplaceAll(s, "\n", "\n    ") + "\n"
	}
	switch it.Kind {
	case proto.ChatUser:
		return "\n> " + strings.ReplaceAll(it.Text, "\n", "\n> ") + "\n"
	case proto.ChatTool:
		mark := "·"
		switch {
		case it.Running:
			mark = "…"
		case it.OK != nil && *it.OK:
			mark = "✓"
		case it.OK != nil:
			mark = "✗"
		}
		out := fmt.Sprintf("  %s %s%s\n", mark, it.Title, live)
		lines := strings.Split(it.Text, "\n")
		if len(lines) > 6 {
			lines = append(lines[:3], fmt.Sprintf("… %d more lines", len(lines)-3))
		}
		return out + indent(strings.TrimRight(strings.Join(lines, "\n"), "\n"))
	case proto.ChatReasoning:
		return "  (thinking)" + live + "\n"
	case proto.ChatSystem:
		return "  -- " + it.Text + "\n"
	default:
		return "\n" + it.Text + live + "\n"
	}
}
