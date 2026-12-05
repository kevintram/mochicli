package app

import (
	"bytes"
	"context"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpInput is every tool's input: the arguments after the command path.
type mcpInput struct {
	Args  []string `json:"args,omitempty" jsonschema:"arguments and options after the command name, as on the command line"`
	Stdin string   `json:"stdin,omitempty" jsonschema:"text passed on stdin, for --content or --batch"`
}

type mcpOutput struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr,omitempty"`
}

func toolName(path string) string { return strings.ReplaceAll(path, " ", "_") }

func mcpRun(c *Ctx) error {
	server := newMCPServer(c.App)
	return server.Run(c.Context, &mcp.StdioTransport{})
}

func newMCPServer(parent *App) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mochicli", Version: Version}, nil)
	// One App runs one command at a time; the API is serialized anyway.
	var mu sync.Mutex
	for _, cmd := range commands {
		if cmd.Path == "mcp-server" {
			continue
		}
		cmd := cmd
		tool := &mcp.Tool{
			Name:        toolName(cmd.Path),
			Description: cmd.help(),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !cmd.Write},
		}
		mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpInput) (*mcp.CallToolResult, mcpOutput, error) {
			mu.Lock()
			defer mu.Unlock()
			args := append(strings.Fields(cmd.Path), in.Args...)
			if cmd.Table != nil && !hasFormat(in.Args) {
				args = append(args, "--format", "json")
			}
			var stdout, stderr bytes.Buffer
			run := *parent
			run.Stdin = strings.NewReader(in.Stdin)
			run.Stdout, run.Stderr = &stdout, &stderr
			run.MCP = true
			code := run.Run(ctx, args)
			parent.client, parent.cfg = run.client, run.cfg
			out := mcpOutput{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}
			if code == ExitOK && out.Stdout == "" && cmd.Write {
				out.Stdout = "ok\n"
			}
			text := out.Stdout
			if code != ExitOK && out.Stderr != "" {
				text += out.Stderr
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: text}},
				IsError: code != ExitOK,
			}, out, nil
		})
	}
	return server
}

func hasFormat(args []string) bool {
	for _, a := range args {
		if a == "--format" || strings.HasPrefix(a, "--format=") {
			return true
		}
	}
	return false
}
