package mcp

import "encoding/json"

// JSON-RPC 2.0 error codes used by the server. The reserved range is fixed by
// the specification; MCP adds no codes of its own that this server needs.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// rpcRequest is an incoming request or notification. A request carries an id;
// a notification does not, and must never be answered.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// notification reports whether the message must go unanswered: no id at all,
// or an explicit null id.
func (r *rpcRequest) notification() bool {
	return len(r.ID) == 0 || string(r.ID) == "null"
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func errorf(code int, msg string) *rpcError { return &rpcError{Code: code, Message: msg} }

// rpcResponse is a reply. Exactly one of Result and Error is set; the id is
// echoed verbatim, and is null for a reply to a message whose id could not be
// read.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

func newResponse(id json.RawMessage, result any, rerr *rpcError) rpcResponse {
	if len(id) == 0 {
		id = nullID
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Result: result, Error: rerr}
}
