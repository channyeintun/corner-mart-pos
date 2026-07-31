package assistant

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// A text-level tool protocol, for engines that generate text and nothing else.
//
// The OpenAI-compatible server path gets tool calling for free: the server
// formats the schema, constrains the decode, and hands back structured calls.
// The embedded C API is text in, text out — LiteRT-LM's C surface has no
// tool-call entry point — so when the model is linked into this binary the
// protocol has to live here instead.
//
// It is deliberately the dullest thing that works: ask for one JSON object on
// its own line, and read one back. A 2B model follows that far more reliably
// than it follows a bespoke syntax, and every failure mode is a parse this file
// can be tested against.

// toolPrompt renders the tool list into instructions a text model can follow.
func toolPrompt(tools []ToolSpec) string {
	if len(tools) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nYou can look things up before answering. To do so, reply with " +
		"exactly one line of JSON and nothing else:\n" +
		`{"tool": "<name>", "arguments": {…}}` + "\n\n" +
		"You will then be given the result and asked again. When you have what you need, " +
		"reply with your answer as ordinary text and no JSON.\n\nThe tools are:\n")
	for _, t := range tools {
		fmt.Fprintf(&b, "- %s: %s\n", t.Name, t.Description)
		if props, ok := t.Schema["properties"].(map[string]any); ok && len(props) > 0 {
			names := make([]string, 0, len(props))
			for name := range props {
				names = append(names, name)
			}
			// Sorted, so the prompt is byte-identical between runs and a
			// prompt cache is not invalidated by map iteration order.
			sortStrings(names)
			fmt.Fprintf(&b, "  arguments: %s\n", strings.Join(names, ", "))
		}
	}
	return b.String()
}

// parseToolCall looks for a tool request in generated text.
//
// It returns ok=false for ordinary prose, which is the signal that the model
// has finished and is answering. Being strict here matters in one direction
// only: mistaking prose for a tool call wastes a round, while mistaking a tool
// call for prose shows the operator raw JSON.
func parseToolCall(text string) (ToolCall, bool) {
	for _, line := range candidateLines(text) {
		var probe struct {
			Tool      string          `json:"tool"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Args      json.RawMessage `json:"args"`
		}
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			continue
		}
		name := probe.Tool
		if name == "" {
			name = probe.Name
		}
		if name == "" {
			continue
		}
		args := probe.Arguments
		if len(args) == 0 {
			args = probe.Args
		}
		if len(args) == 0 || !json.Valid(args) {
			args = json.RawMessage("{}")
		}
		return ToolCall{ID: "call_" + name, Name: name, Args: args}, true
	}
	return ToolCall{}, false
}

// candidateLines yields the things in generated text that might be a JSON
// object: whole lines, and the contents of fenced code blocks. Small models
// wrap JSON in ``` about half the time no matter what the prompt says.
func candidateLines(text string) []string {
	var out []string
	inFence := false
	var fenced strings.Builder
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") {
			if inFence {
				out = append(out, strings.TrimSpace(fenced.String()))
				fenced.Reset()
			}
			inFence = !inFence
			continue
		}
		if inFence {
			fenced.WriteString(line)
			continue
		}
		if strings.HasPrefix(line, "{") && strings.HasSuffix(line, "}") {
			out = append(out, line)
		}
	}
	if fenced.Len() > 0 {
		out = append(out, strings.TrimSpace(fenced.String()))
	}
	// The whole response, in case the model emitted bare JSON across lines.
	whole := strings.TrimSpace(text)
	if strings.HasPrefix(whole, "{") && strings.HasSuffix(whole, "}") {
		out = append(out, whole)
	}
	return out
}

// renderChat flattens a conversation into a single prompt.
//
// The C API takes one span of text, so the turn structure has to be spelled
// out rather than passed as roles.
func renderChat(msgs []Message, tools []ToolSpec) string {
	var b strings.Builder
	for _, m := range msgs {
		switch m.Role {
		case RoleSystem:
			b.WriteString(m.Text)
			b.WriteString(toolPrompt(tools))
			b.WriteString("\n\n")
		case RoleUser:
			b.WriteString("Shopkeeper: ")
			b.WriteString(m.Text)
			b.WriteString("\n")
		case RoleAssistant:
			if strings.TrimSpace(m.Text) != "" {
				b.WriteString("Assistant: ")
				b.WriteString(m.Text)
				b.WriteString("\n")
			}
			for _, c := range m.Calls {
				fmt.Fprintf(&b, "Assistant: {\"tool\": %q, \"arguments\": %s}\n", c.Name, string(c.Args))
			}
		case RoleTool:
			fmt.Fprintf(&b, "Result of %s: %s\n", m.Name, m.Text)
		}
	}
	b.WriteString("Assistant: ")
	return b.String()
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// approxTokens is a rough size guard for the embedded path, which has no
// server to refuse an over-long prompt on its behalf.
func approxTokens(s string) int { return len(s) / 4 }

var _ = strconv.Itoa
