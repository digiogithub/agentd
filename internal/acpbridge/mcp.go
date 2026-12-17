package acpbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPServerName is the name of the bridge's MCP server in the config given
// to claude, ApproveTool the tool it serves: claude gets
// --permission-prompt-tool mcp__agentd_bridge__approve.
const (
	MCPServerName  = "agentd_bridge"
	ApproveTool    = "approve"
	PermissionTool = "mcp__" + MCPServerName + "__" + ApproveTool
)

// approveRequest is one line from the MCP helper to the bridge over the
// unix socket: the permission prompt tool's arguments plus the bridge
// session the helper was started for.
type approveRequest struct {
	Session   string          `json:"session"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
}

// Decision is the permission prompt tool's answer, returned to claude as the
// tool's single text block (errors reference, "Permission prompt tool
// returned an invalid result"): {"behavior":"allow","updatedInput":{...}}
// or {"behavior":"deny","message":"..."}.
type Decision struct {
	Behavior     string          `json:"behavior"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
	Message      string          `json:"message,omitempty"`
}

func deny(msg string) Decision { return Decision{Behavior: "deny", Message: msg} }

// allow keeps the input unchanged. updatedInput is always sent (the
// original input, {} when none): Claude Code v2.1.86 to v2.1.206 needed it.
func allow(input json.RawMessage) Decision {
	if len(input) == 0 || string(input) == "null" {
		input = json.RawMessage("{}")
	}
	return Decision{Behavior: "allow", UpdatedInput: input}
}

// askBridge sends one request to the bridge's socket and waits (no
// deadline: a person may take long) for the decision. Any failure denies.
func askBridge(ctx context.Context, sock string, req approveRequest) Decision {
	var d net.Dialer
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	conn, err := d.DialContext(dctx, "unix", sock)
	cancel()
	if err != nil {
		return deny("agentd bridge unreachable: " + err.Error())
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	b, _ := json.Marshal(req)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return deny("agentd bridge: " + err.Error())
	}
	line, err := bufio.NewReaderSize(conn, 64<<10).ReadBytes('\n')
	if err != nil {
		return deny("agentd bridge closed the request")
	}
	var dec Decision
	if json.Unmarshal(line, &dec) != nil || (dec.Behavior != "allow" && dec.Behavior != "deny") {
		return deny("agentd bridge: bad answer")
	}
	return dec
}

// NewMCPServer returns the stdio MCP server started by claude through
// --mcp-config (`agentd acp bridge-mcp --sock S --session ID`). Its one tool,
// approve, is claude's --permission-prompt-tool: it forwards the request to
// the bridge over the unix socket sock and blocks until the ACP client
// answers. The result is one text block and no structuredContent, as
// Claude Code requires.
func NewMCPServer(sock, session, version string) *mcp.Server {
	if version == "" {
		version = "dev"
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: MCPServerName, Title: "agentd ACP bridge", Version: version}, nil)
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tool_name":   map[string]any{"type": "string", "description": "Tool that needs permission"},
			"input":       map[string]any{"type": "object", "description": "The tool's input"},
			"tool_use_id": map[string]any{"type": "string", "description": "Id of the tool_use block"},
		},
		"required": []string{"tool_name"},
	}
	srv.AddTool(&mcp.Tool{
		Name:        ApproveTool,
		Description: "Permission prompt for Claude Code: asks the person at the ACP client (agentd) to allow or deny a tool call.",
		InputSchema: schema,
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args struct {
			ToolName  string          `json:"tool_name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
		}
		var dec Decision
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || args.ToolName == "" {
			dec = deny(fmt.Sprintf("agentd bridge: bad permission request: %v", err))
		} else {
			dec = askBridge(ctx, sock, approveRequest{Session: session, ToolName: args.ToolName,
				Input: args.Input, ToolUseID: args.ToolUseID})
		}
		b, _ := json.Marshal(dec)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil
	})
	return srv
}

// RunMCP serves NewMCPServer on stdio until claude closes it.
func RunMCP(ctx context.Context, sock, session, version string) error {
	return NewMCPServer(sock, session, version).Run(ctx, &mcp.StdioTransport{})
}
