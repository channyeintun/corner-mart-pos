package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// HTTPEngine talks to any server speaking the OpenAI chat-completions shape.
//
// That covers the LiteRT-LM CLI's server mode, Ollama, llama.cpp and LM Studio.
// Targeting the protocol rather than one product is deliberate: a shop that
// already runs a local model should be able to point the till at it, and this
// file should not need editing when the runtime underneath changes.
type HTTPEngine struct {
	cfg    Config
	client *http.Client

	// Readiness is checked on every page render, so the result is cached
	// briefly. Without this, a dead server would add its connect timeout to
	// every navigation in the app.
	mu         sync.Mutex
	lastProbe  time.Time
	lastResult error
	lastGood   time.Time
}

// NewHTTP builds an engine from config. It performs no I/O.
func NewHTTP(cfg Config) *HTTPEngine {
	cfg = cfg.Defaults()
	return &HTTPEngine{
		cfg: cfg,
		client: &http.Client{
			Timeout: cfg.Timeout,
			// A local model is a local process; there is no reason to follow a
			// redirect off the host an operator configured.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (e *HTTPEngine) Describe() string {
	if !e.cfg.Enabled() {
		return ""
	}
	return e.cfg.Model + " @ " + e.cfg.BaseURL
}

const (
	probeInterval = 30 * time.Second

	// How long a server that answered once is still assumed to be there.
	//
	// This exists because of how local inference actually behaves: LiteRT-LM's
	// server handles one request at a time, so for the entire minute it spends
	// generating an answer it accepts nothing else. A probe during that window
	// times out even though the model is working perfectly — and without this
	// grace the Assistant link would vanish from the menu exactly while
	// somebody was waiting for it to reply.
	//
	// A genuinely stopped server still disappears, just after this window
	// rather than instantly.
	stillThereFor = 10 * time.Minute
)

// Ready reports whether the server answers, cached for a short window.
func (e *HTTPEngine) Ready(ctx context.Context) error {
	if !e.cfg.Enabled() {
		return ErrUnavailable
	}
	e.mu.Lock()
	if time.Since(e.lastProbe) < probeInterval {
		err := e.lastResult
		e.mu.Unlock()
		return err
	}
	e.mu.Unlock()

	// Deliberately short: this runs while somebody is waiting for a page.
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, e.url("/models"), nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	e.auth(req)
	resp, err := e.client.Do(req)
	if err == nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			err = fmt.Errorf("%w: server returned %s", ErrUnavailable, resp.Status)
		}
	} else {
		err = fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastProbe = now
	if err == nil {
		e.lastGood = now
		e.lastResult = nil
		return nil
	}
	// A server that answered recently is busy, not gone. Reporting it missing
	// would hide the feature mid-answer, which is when it is most obviously
	// present.
	if !e.lastGood.IsZero() && now.Sub(e.lastGood) < stillThereFor {
		e.lastResult = nil
		// Re-probe sooner than usual, so a server that really did stop is
		// noticed promptly once it stops being merely busy.
		e.lastProbe = now.Add(-probeInterval + 5*time.Second)
		return nil
	}
	e.lastResult = err
	return err
}

// --- wire types --------------------------------------------------------------

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	Name       string         `json:"name,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
}

type wireToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name string `json:"name"`
		// Arguments is a JSON *string* on the wire, not an object. Servers
		// disagree about whether it is ever null, so it is read leniently.
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type wireRequest struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Tools       []wireTool    `json:"tools,omitempty"`
	ToolChoice  string        `json:"tool_choice,omitempty"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
	Stream      bool          `json:"stream"`
}

type wireResponse struct {
	Choices []struct {
		Message      wireMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// Complete asks the model for the next turn.
func (e *HTTPEngine) Complete(ctx context.Context, msgs []Message, tools []ToolSpec) (Reply, error) {
	if !e.cfg.Enabled() {
		return Reply{}, ErrUnavailable
	}

	body := wireRequest{
		Model: e.cfg.Model,
		// A shop assistant reporting figures should be as close to
		// deterministic as the server allows. Creativity is not the job.
		Temperature: 0,
		MaxTokens:   1024,
		Stream:      false,
	}
	for _, m := range msgs {
		wm := wireMessage{
			Role: string(m.Role), Content: m.Text,
			Name: m.Name, ToolCallID: m.CallID,
		}
		for _, c := range m.Calls {
			var wc wireToolCall
			wc.ID, wc.Type = c.ID, "function"
			wc.Function.Name = c.Name
			wc.Function.Arguments = string(c.Args)
			wm.ToolCalls = append(wm.ToolCalls, wc)
		}
		body.Messages = append(body.Messages, wm)
	}
	for _, t := range tools {
		var wt wireTool
		wt.Type = "function"
		wt.Function.Name = t.Name
		wt.Function.Description = t.Description
		wt.Function.Parameters = t.Schema
		body.Tools = append(body.Tools, wt)
	}
	if len(body.Tools) > 0 {
		body.ToolChoice = "auto"
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return Reply{}, fmt.Errorf("assistant: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url("/chat/completions"), bytes.NewReader(raw))
	if err != nil {
		return Reply{}, fmt.Errorf("assistant: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	e.auth(req)

	resp, err := e.client.Do(req)
	if err != nil {
		return Reply{}, classify(err)
	}
	defer resp.Body.Close()

	// Cap the read: a misconfigured endpoint could stream forever.
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Reply{}, fmt.Errorf("assistant: read response: %w", err)
	}

	var out wireResponse
	if err := json.Unmarshal(payload, &out); err != nil {
		return Reply{}, fmt.Errorf("assistant: server returned %s, not JSON: %.200s",
			resp.Status, string(payload))
	}
	if out.Error != nil {
		return Reply{}, fmt.Errorf("assistant: %s", out.Error.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return Reply{}, fmt.Errorf("assistant: server returned %s", resp.Status)
	}
	if len(out.Choices) == 0 {
		return Reply{}, fmt.Errorf("assistant: server returned no choices")
	}

	choice := out.Choices[0].Message
	reply := Reply{
		Text:         strings.TrimSpace(choice.Content),
		PromptTokens: out.Usage.PromptTokens,
		OutputTokens: out.Usage.CompletionTokens,
	}
	for _, c := range choice.ToolCalls {
		args := strings.TrimSpace(c.Function.Arguments)
		if args == "" || args == "null" {
			args = "{}"
		}
		// A small model sometimes emits arguments that are almost JSON. Keep
		// the raw text either way; the tool layer decides what to do with it,
		// and reporting "the model sent this" beats a silent empty call.
		reply.Calls = append(reply.Calls, ToolCall{
			ID:   c.ID,
			Name: c.Function.Name,
			Args: json.RawMessage(args),
		})
	}
	return reply, nil
}

func (e *HTTPEngine) url(path string) string {
	return strings.TrimRight(e.cfg.BaseURL, "/") + path
}

func (e *HTTPEngine) auth(r *http.Request) {
	if e.cfg.APIKey != "" {
		r.Header.Set("Authorization", "Bearer "+e.cfg.APIKey)
	}
}

// classify separates "the model is slow" from "the model is gone". Both arrive
// from http.Client as the same kind of error, and the shopkeeper needs
// different advice for each.
func classify(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", ErrTimedOut, err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: %v", ErrTimedOut, err)
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}
