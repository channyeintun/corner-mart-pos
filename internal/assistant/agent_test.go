package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// fakeEngine replays a scripted set of replies. Every test in this package runs
// against it: the suite must pass on a machine with no model installed, or it
// stops being something anyone runs.
type fakeEngine struct {
	replies []Reply
	err     error
	seen    [][]Message
	tools   []ToolSpec
}

func (f *fakeEngine) Complete(_ context.Context, msgs []Message, tools []ToolSpec) (Reply, error) {
	f.seen = append(f.seen, append([]Message(nil), msgs...))
	f.tools = tools
	if f.err != nil {
		return Reply{}, f.err
	}
	if len(f.replies) == 0 {
		return Reply{Text: "no more scripted replies"}, nil
	}
	r := f.replies[0]
	f.replies = f.replies[1:]
	return r, nil
}
func (f *fakeEngine) Ready(context.Context) error { return nil }
func (f *fakeEngine) Describe() string            { return "fake" }

func toolset(t *testing.T, name string, result string) *Toolset {
	t.Helper()
	ts := NewToolset()
	ts.Add(Tool{
		Spec: ToolSpec{Name: name, Description: "test tool",
			Schema: map[string]any{"type": "object", "properties": map[string]any{}}},
		Run: func(context.Context, json.RawMessage) (string, error) { return result, nil },
	})
	return ts
}

func TestAnswersWithoutToolsWhenNoneNeeded(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{{Text: "We open at eight."}}}
	a := &Agent{Engine: eng, Tools: NewToolset()}
	got, err := a.Run(context.Background(), nil, "when do we open?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "We open at eight." {
		t.Errorf("text = %q", got.Text)
	}
	if len(got.Trace) != 0 {
		t.Errorf("expected no tool calls, got %d", len(got.Trace))
	}
}

func TestRunsAToolAndFeedsTheResultBack(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{
		{Calls: []ToolCall{{ID: "1", Name: "sales", Args: json.RawMessage(`{"period":"week"}`)}}},
		{Text: "Revenue was $412.00."},
	}}
	a := &Agent{Engine: eng, Tools: toolset(t, "sales", "Revenue was $412.00.")}

	got, err := a.Run(context.Background(), nil, "how did we do?")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "Revenue was $412.00." {
		t.Errorf("text = %q", got.Text)
	}
	if len(got.Trace) != 1 || got.Trace[0].Tool != "sales" {
		t.Fatalf("trace = %+v", got.Trace)
	}
	if got.Trace[0].Result != "Revenue was $412.00." {
		t.Errorf("trace result = %q", got.Trace[0].Result)
	}

	// The second call must carry the tool result, or the model is answering blind.
	last := eng.seen[len(eng.seen)-1]
	var sawToolMessage bool
	for _, m := range last {
		if m.Role == RoleTool && strings.Contains(m.Text, "412.00") {
			sawToolMessage = true
		}
	}
	if !sawToolMessage {
		t.Error("the tool result was not sent back to the model")
	}
}

// The trace is what lets an operator check a figure came from the database
// rather than from the model's imagination.
func TestTraceRecordsEveryCall(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{
		{Calls: []ToolCall{
			{ID: "1", Name: "sales", Args: json.RawMessage(`{}`)},
			{ID: "2", Name: "sales", Args: json.RawMessage(`{"period":"today"}`)},
		}},
		{Text: "done"},
	}}
	a := &Agent{Engine: eng, Tools: toolset(t, "sales", "ok")}
	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Trace) != 2 {
		t.Fatalf("expected 2 traced calls, got %d", len(got.Trace))
	}
	if got.Trace[1].Args != `{"period":"today"}` {
		t.Errorf("args not recorded: %q", got.Trace[1].Args)
	}
}

// A model that keeps asking for one more lookup must not spin until the
// request times out.
func TestStopsAfterMaxSteps(t *testing.T) {
	var replies []Reply
	for i := 0; i < 20; i++ {
		replies = append(replies, Reply{Calls: []ToolCall{
			{ID: "x", Name: "sales", Args: json.RawMessage(`{}`)}}})
	}
	replies = append(replies, Reply{Text: "fine, revenue was $10."})
	eng := &fakeEngine{replies: replies}
	a := &Agent{Engine: eng, Tools: toolset(t, "sales", "ok"), Steps: 3}

	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatal(err)
	}
	if got.Steps != 3 {
		t.Errorf("steps = %d, want 3", got.Steps)
	}
	if got.Stopped == "" {
		t.Error("hitting the cap should be reported, not hidden")
	}
	if len(got.Trace) != 3 {
		t.Errorf("expected 3 tool rounds, got %d", len(got.Trace))
	}
	// It still has to say something.
	if got.Text == "" {
		t.Error("no answer produced after hitting the cap")
	}
}

func TestUnknownToolIsReportedToTheModelNotFatal(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{
		{Calls: []ToolCall{{ID: "1", Name: "does_not_exist", Args: json.RawMessage(`{}`)}}},
		{Text: "I used the right tool the second time."},
	}}
	a := &Agent{Engine: eng, Tools: toolset(t, "sales", "ok")}
	got, err := a.Run(context.Background(), nil, "q")
	if err != nil {
		t.Fatalf("an unknown tool should not end the conversation: %v", err)
	}
	if !strings.Contains(got.Trace[0].Result, "no tool called") {
		t.Errorf("result = %q", got.Trace[0].Result)
	}
	if !strings.Contains(got.Trace[0].Result, "sales") {
		t.Error("the model should be told which tools do exist")
	}
}

func TestMalformedArgumentsAreReportedNotFatal(t *testing.T) {
	ts := toolset(t, "sales", "ok")
	got := ts.Invoke(context.Background(), ToolCall{
		Name: "sales", Args: json.RawMessage(`{"period": `)})
	if !strings.Contains(got, "not valid JSON") {
		t.Errorf("got %q", got)
	}
}

func TestToolErrorsComeBackAsText(t *testing.T) {
	ts := NewToolset()
	ts.Add(Tool{
		Spec: ToolSpec{Name: "boom"},
		Run: func(context.Context, json.RawMessage) (string, error) {
			return "", errors.New("the database is asleep")
		},
	})
	got := ts.Invoke(context.Background(), ToolCall{Name: "boom", Args: json.RawMessage(`{}`)})
	if !strings.Contains(got, "the database is asleep") {
		t.Errorf("got %q", got)
	}
}

func TestEngineFailureSurfaces(t *testing.T) {
	eng := &fakeEngine{err: ErrUnavailable}
	a := &Agent{Engine: eng, Tools: NewToolset()}
	_, err := a.Run(context.Background(), nil, "q")
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestNoEngineIsUnavailableNotAPanic(t *testing.T) {
	a := &Agent{}
	if _, err := a.Run(context.Background(), nil, "q"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

// The system prompt has to reach the model, because it carries the rule about
// not inventing figures.
func TestSystemPromptIsSent(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{{Text: "hi"}}}
	a := &Agent{Engine: eng, Tools: NewToolset()}
	if _, err := a.Run(context.Background(), nil, "q"); err != nil {
		t.Fatal(err)
	}
	first := eng.seen[0]
	if len(first) == 0 || first[0].Role != RoleSystem {
		t.Fatal("no system message sent")
	}
	for _, want := range []string{"must come from a tool result", "cannot change anything"} {
		if !strings.Contains(first[0].Text, want) {
			t.Errorf("system prompt is missing %q", want)
		}
	}
}

func TestHistoryIsCarried(t *testing.T) {
	eng := &fakeEngine{replies: []Reply{{Text: "ok"}}}
	a := &Agent{Engine: eng, Tools: NewToolset()}
	history := []Message{
		{Role: RoleUser, Text: "what sold best?"},
		{Role: RoleAssistant, Text: "Lager."},
	}
	if _, err := a.Run(context.Background(), history, "and worst?"); err != nil {
		t.Fatal(err)
	}
	sent := eng.seen[0]
	if len(sent) != 4 {
		t.Fatalf("expected system + 2 history + question, got %d", len(sent))
	}
	if sent[3].Text != "and worst?" {
		t.Errorf("question was not last: %q", sent[3].Text)
	}
}

func TestCancelledContextStopsTheLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	eng := &fakeEngine{replies: []Reply{
		{Calls: []ToolCall{{ID: "1", Name: "sales", Args: json.RawMessage(`{}`)}}},
		{Text: "should not get here"},
	}}
	ts := NewToolset()
	ts.Add(Tool{
		Spec: ToolSpec{Name: "sales"},
		Run: func(context.Context, json.RawMessage) (string, error) {
			cancel() // the operator navigated away mid-answer
			return "ok", nil
		},
	})
	a := &Agent{Engine: eng, Tools: ts}
	if _, err := a.Run(ctx, nil, "q"); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestToolSpecsAreStablyOrdered(t *testing.T) {
	ts := NewToolset()
	for _, n := range []string{"zebra", "apple", "mango"} {
		ts.Add(Tool{Spec: ToolSpec{Name: n}})
	}
	first := ts.Specs()
	for i := 0; i < 5; i++ {
		got := ts.Specs()
		for j := range got {
			if got[j].Name != first[j].Name {
				t.Fatalf("tool order changed between calls: %v vs %v", first, got)
			}
		}
	}
	if first[0].Name != "apple" {
		t.Errorf("not sorted: %v", first)
	}
}
