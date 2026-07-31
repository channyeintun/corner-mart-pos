// Package assistant runs a small language model against the shop's own data.
//
// The model runs on the shop's machine, not in a datacentre. Nothing about a
// till's takings, its margins, or its customers should have to leave the
// premises to answer "what sold badly last week", and a shop with a flaky
// connection should not lose the feature when the line drops.
//
// # Why HTTP and not a library
//
// LiteRT-LM's own runtime is C++. Binding to it would mean cgo, and cgo is the
// one thing this project has consistently refused: the SQLite driver is pure Go
// for the same reason. A cgo dependency would cost cross-compilation, the
// single static binary, and the "copy one file to the counter machine" story.
//
// LiteRT-LM's CLI exposes an OpenAI-compatible server, so the POS can speak
// plain HTTP to it from pure Go and keep every one of those properties. The
// same wire format means Ollama or llama.cpp work unchanged if a shop already
// runs one, which is why this package targets the protocol rather than the
// product.
//
// # The trade this makes
//
// It is a second process. That is a real cost against "one binary", and the
// design answers it by making the assistant strictly optional: when the model
// is not reachable the feature hides itself and the till is unaffected. A shop
// that never sets it up never knows it exists, and no code path in a sale ever
// waits on a model.
package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Role is who said a thing.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one turn of a conversation.
type Message struct {
	Role Role   `json:"role"`
	Text string `json:"content"`

	// Name and CallID carry a tool result back to the model.
	Name   string `json:"name,omitempty"`
	CallID string `json:"tool_call_id,omitempty"`

	// Calls is what the model asked to run, on an assistant turn.
	Calls []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is the model asking for a tool to be run.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"arguments"`
}

// ToolSpec describes a tool to the model.
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"parameters"`
}

// Reply is one response from the model.
type Reply struct {
	Text  string
	Calls []ToolCall

	// Usage is best-effort; not every server reports it.
	PromptTokens int
	OutputTokens int
}

// Engine is a model that can be asked things. It exists so the agent loop, the
// tools, and every test can run against something that is not a network call —
// the suite must never need a model on the machine to pass.
type Engine interface {
	// Complete asks for the next assistant turn.
	Complete(ctx context.Context, msgs []Message, tools []ToolSpec) (Reply, error)

	// Ready reports whether the model can be reached right now. It is called
	// on page render, so it must be cheap and must never block for long.
	Ready(ctx context.Context) error

	// Describe names the backing model, for the settings page.
	Describe() string
}

// ErrUnavailable means no model is configured or reachable. Callers treat it as
// "hide the feature", never as an error worth showing on a till.
var ErrUnavailable = errors.New("assistant: no model available")

// Config is what an operator sets.
type Config struct {
	// BaseURL of an OpenAI-compatible server, e.g. http://127.0.0.1:8081/v1
	// for the LiteRT-LM CLI, or http://127.0.0.1:11434/v1 for Ollama. Empty
	// disables the assistant entirely.
	BaseURL string

	// Model is the id to ask for, e.g. gemma-4-E2B-it.
	Model string

	// APIKey is sent as a bearer token when set. A local server usually needs
	// none, but a shop putting the model on another machine on the LAN may.
	APIKey string

	// Timeout bounds a single completion. A small model on a counter PC is not
	// fast, and the operator is watching a spinner.
	Timeout time.Duration

	// MaxSteps bounds the tool-calling loop. Without it a model that keeps
	// asking for one more lookup would spin until the timeout.
	MaxSteps int
}

// Defaults fills in what an operator did not set.
func (c Config) Defaults() Config {
	if c.Model == "" {
		c.Model = "gemma-4-E2B-it"
	}
	if c.Timeout <= 0 {
		c.Timeout = 90 * time.Second
	}
	if c.MaxSteps <= 0 {
		c.MaxSteps = 6
	}
	return c
}

// Enabled reports whether an operator has pointed us at a server at all.
func (c Config) Enabled() bool { return c.BaseURL != "" }
