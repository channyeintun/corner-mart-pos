package assistant

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Agent runs the ask → call tools → answer loop.
type Agent struct {
	Engine Engine
	Tools  *Toolset
	Steps  int // maximum tool rounds; zero means the config default

	// Language is what to answer in. The zero value means English.
	Language Language
}

// Trace records what happened, so the UI can show which figures the answer was
// built from. An assistant that says "revenue was $4,812" is only useful if the
// operator can see it asked sales_summary and got that number back — otherwise
// there is no way to tell a real figure from an invented one.
type Trace struct {
	Tool   string
	Args   string
	Result string
	Took   time.Duration
}

// Answer is the end of one conversation turn.
type Answer struct {
	Text    string
	Trace   []Trace
	Steps   int
	Stopped string // set when the loop hit a limit rather than finishing

	// WrongLanguage is set when the model answered in a script the reader
	// cannot be expected to read, and would not correct it when asked.
	WrongLanguage bool

	// Unsupported lists monetary amounts the answer states that appear in none
	// of the tool results. Empty is the normal case; anything here means a
	// figure reached the screen without having come from the books.
	Unsupported []string
}

// The system prompt, and why it is shaped like this.
//
// It was twice this length, with the formatting and language rules appended at
// the end. Against Gemma 4 E2B that cost tool calling outright: asked
// "ဒီလအရောင်းအစီရင်ခံပါ" the model named sales_summary in prose and asked which
// period the shopkeeper wanted, instead of calling it. Removing either of the
// last two rules restored it, which is the tell — no single rule was wrong, the
// tail had simply grown long enough to crowd out the instruction that mattered.
//
// So: kept short, and the tool imperative goes last, nearest the user's turn,
// where a small model weights it most. Measured on the four questions in
// TestPromptKeepsToolCallingLast's sibling probe, this ordering called a tool
// 4 times out of 4 where the previous one managed 1.
//
// The "never ask a question back" rule is there for the same failure: a terse
// imperative in Burmese was read as ambiguous, and the model hedged rather than
// picking the obvious reading.
func systemPromptFor(l Language) string {
	return "You are the assistant inside a corner shop's point-of-sale system. " +
		"You answer the owner's questions about this shop: sales, stock, margins, " +
		"suppliers and running costs.\n\n" +
		l.styleRules() + "\n\n" +
		"Never state a figure that did not come from a tool result here. You cannot " +
		"change anything: no sales, no stock, no prices, no accounts. If asked to, " +
		"name the screen that does it.\n\n" +
		"Always call a tool before answering a question about this shop, and use as " +
		"few as you need — one is usually enough. Never ask the shopkeeper a question " +
		"back and never ask for confirmation — if a request is short, take the most " +
		"likely reading and call the tool."
}

// Run answers one question.
func (a *Agent) Run(ctx context.Context, history []Message, question string) (Answer, error) {
	if a.Engine == nil {
		return Answer{}, ErrUnavailable
	}
	steps := a.Steps
	if steps <= 0 {
		steps = 6
	}

	lang := a.Language
	if lang.InScript == nil {
		lang = LanguageFor("en")
	}

	msgs := make([]Message, 0, len(history)+4)
	msgs = append(msgs, Message{Role: RoleSystem, Text: systemPromptFor(lang)})
	msgs = append(msgs, history...)
	msgs = append(msgs, Message{Role: RoleUser, Text: question})

	var specs []ToolSpec
	if a.Tools != nil {
		specs = a.Tools.Specs()
	}

	out := Answer{}
	for step := 0; step < steps; step++ {
		out.Steps = step + 1
		reply, err := a.Engine.Complete(ctx, msgs, specs)
		if err != nil {
			return out, err
		}

		if len(reply.Calls) == 0 {
			out.Text = strings.TrimSpace(reply.Text)
			if out.Text == "" {
				out.Text = "I could not work that one out."
			}
			out.Text, out.WrongLanguage = a.ensureLanguage(ctx, lang, msgs, out.Text)
			out.Unsupported = UnsupportedFigures(out.Text, out.Trace)
			return out, nil
		}

		// Record the assistant's turn before the results, or the model loses
		// track of what it asked for.
		msgs = append(msgs, Message{Role: RoleAssistant, Text: reply.Text, Calls: reply.Calls})

		for _, call := range reply.Calls {
			started := time.Now()
			result := a.Tools.Invoke(ctx, call)
			out.Trace = append(out.Trace, Trace{
				Tool:   call.Name,
				Args:   string(call.Args),
				Result: result,
				Took:   time.Since(started),
			})
			msgs = append(msgs, Message{
				Role: RoleTool, Name: call.Name, CallID: call.ID, Text: result,
			})
		}

		// The context may have expired while tools ran.
		if err := ctx.Err(); err != nil {
			return out, err
		}
	}

	// Out of steps. Rather than returning nothing, ask for a plain answer from
	// what has already been gathered — by this point the tool results usually
	// contain the answer and the model is just circling.
	out.Stopped = fmt.Sprintf("stopped after %d rounds of tool calls", steps)
	msgs = append(msgs, Message{
		Role: RoleUser,
		Text: "Answer now using only what the tools have already returned. Do not ask for more.",
	})
	final, err := a.Engine.Complete(ctx, msgs, nil)
	if err != nil {
		return out, err
	}
	out.Text = strings.TrimSpace(final.Text)
	if out.Text == "" {
		out.Text = "I gathered the figures but could not summarise them."
	}
	out.Unsupported = UnsupportedFigures(out.Text, out.Trace)
	return out, nil
}

// ensureLanguage gives the model one chance to correct an answer written in the
// wrong script.
//
// One retry rather than a loop: if naming the language twice does not work, a
// third time will not either, and the shopkeeper is already waiting. Returning
// the original text alongside the flag lets the caller decide what to show —
// throwing the answer away entirely would lose figures that are probably
// correct even when the words around them are not readable.
func (a *Agent) ensureLanguage(ctx context.Context, lang Language, msgs []Message, answer string) (string, bool) {
	if !lang.WrongScript(answer) {
		return answer, false
	}
	msgs = append(msgs,
		Message{Role: RoleAssistant, Text: answer},
		Message{Role: RoleUser, Text: fmt.Sprintf(
			"That was not %s. Write the same answer again, entirely in %s using %s script, "+
				"keeping every amount exactly as it was.",
			lang.Name, lang.Name, lang.Script)},
	)
	retry, err := a.Engine.Complete(ctx, msgs, nil)
	if err != nil {
		return answer, true
	}
	corrected := strings.TrimSpace(retry.Text)
	if corrected == "" || lang.WrongScript(corrected) {
		return answer, true
	}
	return corrected, false
}

// SystemPromptFor exposes the exact prompt sent for a language, so it can be
// inspected and diffed rather than guessed at.
func SystemPromptFor(l Language) string { return systemPromptFor(l) }
