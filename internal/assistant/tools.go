package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Tool is something the model may ask to run.
type Tool struct {
	Spec ToolSpec
	Run  func(ctx context.Context, args json.RawMessage) (string, error)
}

// Toolset is the collection offered to a model, keyed by name.
type Toolset struct {
	tools map[string]Tool
}

// NewToolset builds an empty set.
func NewToolset() *Toolset { return &Toolset{tools: map[string]Tool{}} }

// Add registers a tool.
func (t *Toolset) Add(tool Tool) { t.tools[tool.Spec.Name] = tool }

// Specs returns what the model is told about, in a stable order so the prompt
// does not change shape between requests.
func (t *Toolset) Specs() []ToolSpec {
	out := make([]ToolSpec, 0, len(t.tools))
	for _, tool := range t.tools {
		out = append(out, tool.Spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Invoke runs a tool by name.
//
// A model that asks for a tool that does not exist, or sends arguments that are
// not valid JSON, gets a plain description of what went wrong rather than an
// error that ends the conversation. Small models routinely do both, and the
// usual recovery — telling them and letting them try again — works.
func (t *Toolset) Invoke(ctx context.Context, call ToolCall) string {
	tool, ok := t.tools[call.Name]
	if !ok {
		names := make([]string, 0, len(t.tools))
		for n := range t.tools {
			names = append(names, n)
		}
		sort.Strings(names)
		return fmt.Sprintf("There is no tool called %q. The tools available are: %s.",
			call.Name, strings.Join(names, ", "))
	}
	if !json.Valid(call.Args) {
		return fmt.Sprintf("The arguments for %s were not valid JSON. Send a JSON object.", call.Name)
	}
	out, err := tool.Run(ctx, call.Args)
	if err != nil {
		return fmt.Sprintf("%s failed: %v", call.Name, err)
	}
	return out
}

// Len reports how many tools are registered.
func (t *Toolset) Len() int { return len(t.tools) }

// --- argument helpers --------------------------------------------------------

// period turns the words a model is likely to use into a date range. Anything
// unrecognised falls back to the last 30 days rather than erroring, because a
// slightly wrong window is more useful than a refusal.
func period(name string, now time.Time) (from, to time.Time, label string) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "today":
		return today, today.AddDate(0, 0, 1), "today"
	case "yesterday":
		return today.AddDate(0, 0, -1), today, "yesterday"
	case "week", "7d", "7 days", "last 7 days":
		return today.AddDate(0, 0, -6), today.AddDate(0, 0, 1), "the last 7 days"
	case "month", "this month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return start, start.AddDate(0, 1, 0), "this month"
	case "all", "all time":
		return time.Date(2000, 1, 1, 0, 0, 0, 0, now.Location()), today.AddDate(0, 0, 1), "all time"
	default:
		return today.AddDate(0, 0, -29), today.AddDate(0, 0, 1), "the last 30 days"
	}
}

// periodSchema is the shared shape for tools that take a window.
func periodSchema(extra map[string]any) map[string]any {
	props := map[string]any{
		"period": map[string]any{
			"type":        "string",
			"description": "One of: today, yesterday, week, month, all. Defaults to the last 30 days.",
			"enum":        []string{"today", "yesterday", "week", "month", "all"},
		},
	}
	for k, v := range extra {
		props[k] = v
	}
	return map[string]any{"type": "object", "properties": props}
}

type periodArgs struct {
	Period string `json:"period"`
	Limit  int    `json:"limit"`
	Query  string `json:"query"`
}

func decode(args json.RawMessage) periodArgs {
	var a periodArgs
	// A small model sometimes sends numbers as strings; ignoring a decode
	// failure and using defaults beats failing the call.
	_ = json.Unmarshal(args, &a)
	if a.Limit <= 0 || a.Limit > 25 {
		a.Limit = 10
	}
	return a
}
