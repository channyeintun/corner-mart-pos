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
}

// systemPrompt frames the job.
//
// The rules about not inventing figures are not decoration. A small model asked
// about takings will happily produce a plausible number, and a plausible number
// on a shop's screen is worse than no answer — it looks exactly like a real one.
const systemPrompt = `You are the assistant inside a corner shop's point-of-sale system.
You help the owner understand their own shop: sales, stock, margins, suppliers and running costs.

Rules you must follow:
- Every figure you state must come from a tool result in this conversation. Never estimate, never
  guess, and never carry a number over from general knowledge. If a tool has not given you a
  number, say you do not have it.
- Prefer calling a tool over answering from memory. If a question needs data, get the data.
- You cannot change anything. You have no way to record a sale, move stock, alter a price or post
  to the accounts. If the owner asks you to do one of those, explain what you would do and which
  screen does it, and let them do it.
- Answer briefly and in plain language. The person reading is behind a counter, not at a desk.
- Amounts already include the shop's currency symbol when a tool gives them to you. Repeat them as
  they came.
- Write plain sentences. No markdown, no asterisks, no headings. Use a short list only when the
  answer really is a list.`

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
	msgs = append(msgs, Message{Role: RoleSystem, Text: systemPrompt + lang.instruction()})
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
