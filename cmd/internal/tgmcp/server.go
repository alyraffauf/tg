package tgmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alyraffauf/tg/cmd/internal/termui"
)

var (
	readOnly         = &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	watch            = &mcp.ToolAnnotations{ReadOnlyHint: true}
	write            = &mcp.ToolAnnotations{DestructiveHint: new(false)}
	idempotentWrite  = &mcp.ToolAnnotations{DestructiveHint: new(false), IdempotentHint: true}
	destructive      = &mcp.ToolAnnotations{DestructiveHint: new(true)}
	idempotentDelete = &mcp.ToolAnnotations{DestructiveHint: new(true), IdempotentHint: true}
)

type tool struct {
	spec       *mcp.Tool
	path       string
	check      func(*call) error
	run        func(*call, context.Context) (any, error)
	input      *jsonschema.Resolved
	output     *schema
	resultType reflect.Type
}

func resolve(s *schema) *jsonschema.Resolved {
	v, err := s.Resolve(nil)
	if err != nil {
		panic(err)
	}
	return v
}

type handler[T any] func(*call, context.Context) (*T, error)

func define[T any](name string, hints *mcp.ToolAnnotations, path string, run handler[T], description string, params ...param) tool {
	return checked(name, hints, path, run, nil, description, params...)
}

func checked[T any](name string, hints *mcp.ToolAnnotations, path string, run handler[T], check func(*call) error, description string, params ...param) tool {
	typ := reflect.TypeFor[T]()
	input, validator := inputSchema(params)
	output := resultSchema(typ)
	words := strings.Split(name, "_")
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return tool{
		spec: &mcp.Tool{
			Name: name, Title: strings.Join(words, " "), Description: description,
			Annotations: hints, InputSchema: input, OutputSchema: output,
			Meta: mcp.Meta{"fastmcp": map[string]any{"tags": []string{}}},
		},
		path: path, check: check, input: validator, output: output, resultType: typ,
		run: func(c *call, ctx context.Context) (any, error) {
			result, err := run(c, ctx)
			if result == nil {
				return nil, err
			}
			return result, err
		},
	}
}

func tools() []tool {
	return slices.Concat(ticketTools(), repoTools(), accountTools(), pipelineTools())
}

func newServer(cfg settings) *mcp.Server {
	// Keep the capabilities advertised by the original stdio server, even
	// though its prompt and resource lists are empty.
	const capabilities = `{"logging":{},"prompts":{"listChanged":true},"resources":{"subscribe":false,"listChanged":true},"tools":{"listChanged":true}}`
	var caps mcp.ServerCapabilities
	if err := json.Unmarshal([]byte(capabilities), &caps); err != nil {
		panic(err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "tgmcp", Version: termui.Version}, &mcp.ServerOptions{
		Instructions: "Tools for Tangled, a Git forge on ATProto. Use them to manage\nrepositories, issues, and pull requests, inspect patches, and monitor CI pipelines.",
		Capabilities: &caps,
	})
	for _, t := range tools() {
		server.AddTool(t.spec, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			result, err := t.invoke(ctx, cfg, req.Params.Arguments)
			if err != nil {
				result = new(mcp.CallToolResult)
				result.SetError(err)
			}
			return result, nil
		})
	}
	return server
}

func (t tool) invoke(ctx context.Context, cfg settings, raw json.RawMessage) (*mcp.CallToolResult, error) {
	c, err := t.arguments(raw, cfg.timeout)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	if err = c.configure(ctx, cfg.flags); err != nil {
		if _, ok := errors.AsType[toolError](err); ok {
			return nil, err
		}
		return nil, operationError(t.path, err, nil)
	}
	result, err := t.run(c, ctx)
	if c.name != "pipeline_logs" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, toolErrorf("tg timed out after %g seconds. Inspect current state before repeating a write. For slow reads, narrow the request or increase TGMCP_TIMEOUT_SECONDS.", cfg.timeout.Seconds())
	}
	if err != nil {
		var partial []byte
		if result != nil {
			var outputErr error
			partial, outputErr = encodeOutput(result, cfg.maxBytes)
			if outputErr != nil {
				return nil, outputErr
			}
		}
		return nil, operationError(t.path, err, partial)
	}
	return t.response(result, cfg.maxBytes)
}

// The original limit counts tg's indented JSON, including its final
// newline, before FastMCP adds default fields and list wrappers.
func encodeOutput(data any, maxBytes int) ([]byte, error) {
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return nil, err
	}
	if len(encoded) >= maxBytes {
		return nil, toolError("tg output exceeded the byte limit. Narrow the request or increase TGMCP_MAX_OUTPUT_BYTES for large stdout results. Inspect current state before repeating a write. The operation may have succeeded.")
	}
	return encoded, nil
}

func (t tool) response(data any, maxBytes int) (*mcp.CallToolResult, error) {
	if t.spec.Name != "pipeline_logs" {
		if _, err := encodeOutput(data, maxBytes); err != nil {
			return nil, err
		}
	}
	shape := t.output
	wrap := t.resultType.Kind() == reflect.Slice
	if wrap {
		shape = shape.Properties["result"]
	}
	value := project(shape, reflect.ValueOf(data))
	result := &mcp.CallToolResult{StructuredContent: value, Content: []mcp.Content{}}
	if wrap {
		result.StructuredContent = map[string]any{"result": value}
		result.Meta = mcp.Meta{"fastmcp": map[string]bool{"wrap_result": true}}
		items, _ := value.([]any)
		if len(items) == 0 {
			return result, nil
		}
	}
	text, err := textResult(shape, value)
	if err != nil {
		return nil, err
	}
	result.Content = []mcp.Content{&mcp.TextContent{Text: text}}
	return result, nil
}

// toolError messages are displayed directly to MCP clients.
type toolError string

func (e toolError) Error() string { return string(e) }

func toolErrorf(format string, args ...any) error { return toolError(fmt.Sprintf(format, args...)) }

type outputStream struct{ io.Writer }

func (outputStream) Close() error { return nil }

// Run serves the MCP stdio transport until the client disconnects.
func Run(ctx context.Context, in io.Reader, out io.Writer, flags termui.FlagSettings) error {
	cfg, err := fromEnv(flags)
	if err != nil {
		return err
	}
	return newServer(cfg).Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: outputStream{out}})
}
