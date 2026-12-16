// Package mcp is Vale's Model Context Protocol server: the tools an agent
// writes and checks rules with, and the JSON-RPC that carries them. It runs
// beside the agent, in the project, over stdio. It reads the project; only
// its `sync` tool writes or uses the network.
package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
)

const (
	ServerName      = "vale"
	ProtocolVersion = "2024-11-05"
)

// serverInstructions is what a client is told on connecting.
const serverInstructions = `Vale's MCP server is for linting what you write with the project's own rules, and for writing and maintaining those rules with the real engine checking the work. It runs in the project: it reads the .vale.ini found from the directory it was started in and that configuration's StylesPath. Apart from the sync tool, it never writes a file and never makes a network request, so every edit is yours to make with your own tools.

A tool that takes a rule takes it either way: ` + "`rule`" + ` is the YAML itself, for a rule you have not saved; ` + "`path`" + ` is a rule file in the project, read from disk as it is now. Paths are relative to the project.

- scaffold_rule: a valid starter rule for a check type, with the path to save it at.
- diagnose_rule: does the rule compile, and if not, where.
- test_rule: does it flag what it should and leave the rest alone.
- stress_rule: near misses built from the rule's own tokens, for the false positives your cases didn't think of.
- diff_rule: before changing a rule in use, what the change adds and removes over real documents.
- audit_style: defects in a whole style that compiling doesn't catch, and what each rule costs to run.
- lint_text: the project's own configuration over text or a file.
- sync: runs vale sync, installing the packages the configuration names.
- list_rules: the rules the configuration runs on a file.
- explain_rule: what a rule an alert names is, and where it is written.

Prefer checking with these over guessing. To lint files in bulk, run ` + "`vale`" + ` itself.`

// Error is a JSON-RPC error.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Dispatch answers one JSON-RPC method.
func (s *Server) Dispatch(method string, params json.RawMessage) (any, *Error) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": ServerName, "version": s.Version},
			"instructions":    serverInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolList()}, nil
	case "tools/call":
		return s.callTool(params)
	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil
	default:
		return nil, &Error{Code: -32601, Message: "method not found: " + method}
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// maxRequest is the longest message Serve reads.
var maxRequest = 16 << 20

var tooLong = rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
	Error: &Error{Code: -32600, Message: "request too large"}}

// readLine reads one line. A line over maxRequest is read past, not kept.
func readLine(r *bufio.Reader) ([]byte, bool, error) {
	var line []byte
	long := false
	for {
		part, err := r.ReadSlice('\n')
		if !long {
			line = append(line, part...)
		}
		if len(line) > maxRequest {
			line, long = nil, true
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, long, err
		}
	}
}

// Serve answers requests from in on out until in closes: one JSON-RPC
// message a line, as a local MCP server speaks.
func (s *Server) Serve(in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	w := bufio.NewWriter(out)
	for {
		line, long, err := readLine(r)
		if long || len(line) > 0 {
			resp, ok := tooLong, true
			if !long {
				resp, ok = s.handle(line)
			}
			if ok {
				b, merr := json.Marshal(resp)
				if merr != nil {
					return merr
				}
				if _, werr := w.Write(append(b, '\n')); werr != nil {
					return werr
				}
				if werr := w.Flush(); werr != nil {
					return werr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// handle answers one line. A notification gets no answer.
func (s *Server) handle(line []byte) (rpcResponse, bool) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &Error{Code: -32700, Message: "parse error"}}, true
	}
	result, rerr := s.Dispatch(req.Method, req.Params)
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return rpcResponse{}, false
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result = result
	}
	return resp, true
}
