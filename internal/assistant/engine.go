// Package assistant runs a small language model against the shop's own data.
//
// The model runs on the shop's machine, not in a datacentre. Nothing about a
// till's takings, its margins, or its customers should have to leave the
// premises to answer "what sold badly last week", and a shop with a flaky
// connection should not lose the feature when the line drops.
//
// # Two backends, one interface
//
// LiteRT-LM can be reached two ways, and which is right depends on the shop
// rather than on the code, so both exist behind [Engine]:
//
//   - [HTTPEngine] talks to its CLI's OpenAI-compatible server. Pure Go, so the
//     binary still cross-compiles and still ships as one static file; the cost
//     is a second process to start. Ollama and llama.cpp speak the same wire
//     format, so a shop already running one can point at that instead.
//   - [Embedded] links its C API straight in, under `-tags litertlm`. Nothing
//     else to start; the cost is cgo, a C++ toolchain per target, and a Bazel
//     build of LiteRT-LM.
//
// The model file is a multi-gigabyte .litertlm either way, so a local model
// always means a second artefact. The only question is whether cgo comes with
// it — which is why this is a build tag and not a decision made here.
//
// # Strictly optional
//
// When no model is configured or reachable the feature hides itself and the
// till is unaffected. A shop that never sets it up never knows it exists, and
// no code path in a sale ever waits on a model.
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

// ErrTimedOut means the model is there and working, just not fast enough. It is
// deliberately distinct from ErrUnavailable: telling a shopkeeper to go and
// check a process that is running perfectly well is worse than useless.
var ErrTimedOut = errors.New("assistant: the model took too long")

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

	// Timeout bounds a single completion.
	//
	// Measured rather than guessed: Gemma 4 E2B on a laptop CPU answers a
	// one-tool question in about 15 seconds, but summarising a ten-line stock
	// list runs past 90. The default has headroom for the slow case because
	// the alternative — failing a question that would have worked — is the
	// worse outcome for someone who has already waited a minute.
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
		c.Timeout = 4 * time.Minute
	}
	if c.MaxSteps <= 0 {
		c.MaxSteps = 6
	}
	return c
}

// Enabled reports whether an operator has pointed us at a server at all.
func (c Config) Enabled() bool { return c.BaseURL != "" }
