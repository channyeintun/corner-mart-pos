package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/channyeintun/pos/internal/assistant"
	"github.com/channyeintun/pos/internal/config"
	"github.com/channyeintun/pos/internal/store"
)

// The conversation lives in the page, not on the server: it is posted back with
// each question. A shop assistant has no reason to accumulate state a restart
// would lose, and it keeps one cashier's questions out of another's screen.
const (
	maxQuestion = 2000
	maxHistory  = 12 // messages, i.e. six exchanges
)

// assistantReady reports whether the feature should appear at all.
//
// It is called on every page render to decide whether to show the nav item, so
// it must be cheap: the engine caches its probe, and a shop with no model
// configured never makes a network call.
func (s *Server) assistantReady(r *http.Request) bool {
	if s.assistant == nil {
		return false
	}
	return s.assistant.Ready(r.Context()) == nil
}

func (s *Server) getAssistant(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{
		"Title":  s.tr(r).T("assistant.assistant"),
		"Nav":    "assistant",
		"Model":  s.assistant.Describe(),
		"Ready":  s.assistantReady(r),
		"Tools":  s.assistantTools.Specs(),
		"Prompt": "",
	}
	s.renderPage(w, r, "assistant", data)
}

// postAssistantAsk answers one question.
func (s *Server) postAssistantAsk(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, err)
		return
	}
	cat := s.tr(r)

	question := strings.TrimSpace(formString(r, "question"))
	if question == "" {
		s.renderFragment(w, r, "assistant", "assistant_thread", s.view(r, map[string]any{
			"History": decodeHistory(r),
		}))
		return
	}
	if len(question) > maxQuestion {
		question = question[:maxQuestion]
	}

	history := decodeHistory(r)

	// The overall bound has to exceed one completion's, or it cuts off a loop
	// the engine was still happy to run: a question needing a tool costs two
	// completions, and on a counter CPU each can take minutes.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	agent := &assistant.Agent{
		Engine: s.assistant,
		Tools:  s.assistantTools,
		// The shopkeeper reads the app in one language; the answer should
		// arrive in the same one.
		Language: assistant.LanguageFor(string(localeFor(r, settingsFor(s, r)))),
	}
	answer, err := agent.Run(ctx, history, question)

	entry := assistantExchange{Question: question}
	switch {
	case err == nil:
		entry.Answer = answer.Text
		entry.Blocks = assistant.Format(answer.Text)
		entry.Trace = answer.Trace
		entry.Stopped = answer.Stopped
		// A small model asked in Burmese sometimes answers in a neighbouring
		// script. The figures are still shown, with a note, because they are
		// usually right even when the words around them cannot be read.
		entry.WrongLanguage = answer.WrongLanguage
		// A figure nobody can trace back to the books is the one kind of wrong
		// answer that looks exactly like a right one, so it is said plainly
		// rather than left for the operator to notice.
		entry.Unsupported = answer.Unsupported
		if len(answer.Unsupported) > 0 {
			// The amounts and the tools that ran are enough to investigate.
			// The question itself is free text a shopkeeper typed and can name
			// a customer, so it stays out of the log.
			tools := make([]string, 0, len(answer.Trace))
			for _, t := range answer.Trace {
				tools = append(tools, t.Tool)
			}
			s.log.Warn("assistant stated a figure no tool returned",
				"amounts", answer.Unsupported, "tools", tools)
		}
	case errors.Is(err, assistant.ErrUnavailable):
		entry.Error = cat.T("assistant.model_unreachable")
	case errors.Is(err, assistant.ErrTimedOut),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		entry.Error = cat.T("assistant.took_too_long")
	default:
		s.log.Warn("assistant", "error", err)
		entry.Error = cat.T("assistant.went_wrong")
	}

	history = append(history,
		assistant.Message{Role: assistant.RoleUser, Text: question},
		assistant.Message{Role: assistant.RoleAssistant, Text: entry.Answer},
	)
	if len(history) > maxHistory {
		history = history[len(history)-maxHistory:]
	}

	s.renderFragment(w, r, "assistant", "assistant_thread", s.view(r, map[string]any{
		"History":  history,
		"Exchange": entry,
		"Answered": true,
	}))
}

// assistantExchange is one question and what came back, for the template.
type assistantExchange struct {
	Question string
	Answer   string
	Blocks   []assistant.Block
	Error    string
	Stopped  string
	Trace    []assistant.Trace

	// WrongLanguage means the answer came back in a script the reader probably
	// cannot read.
	WrongLanguage bool

	// Unsupported holds any amount in the answer that no tool produced.
	Unsupported []string
}

// decodeHistory reads the conversation the page posted back.
//
// Only the plain text of each turn survives the round trip. Tool calls and
// their results are deliberately not carried: they are large, and nothing the
// browser sends should be able to put words in a tool's mouth on the next turn.
func decodeHistory(r *http.Request) []assistant.Message {
	roles := r.PostForm["history_role"]
	texts := r.PostForm["history_text"]
	if len(roles) != len(texts) {
		return nil
	}
	out := make([]assistant.Message, 0, len(roles))
	for i := range roles {
		role := assistant.Role(roles[i])
		// Anything other than a plain user or assistant turn is dropped: a
		// forged system message is the obvious way to talk past the prompt.
		if role != assistant.RoleUser && role != assistant.RoleAssistant {
			continue
		}
		text := strings.TrimSpace(texts[i])
		if text == "" {
			continue
		}
		if len(text) > maxQuestion {
			text = text[:maxQuestion]
		}
		out = append(out, assistant.Message{Role: role, Text: text})
	}
	if len(out) > maxHistory {
		out = out[len(out)-maxHistory:]
	}
	return out
}

// buildAssistant picks a backend, or none.
//
// An embedded model wins when one is configured: if a shop has gone to the
// trouble of a cgo build there is no reason to prefer a second process. Either
// way a failure here is logged and the feature simply does not appear — a till
// must never fail to start because a model would not load.
func buildAssistant(cfg config.Config, log *slog.Logger) assistant.Engine {
	a := cfg.Assistant
	switch {
	case a.ModelPath != "":
		engine, err := assistant.NewEmbeddedEngine(a.ModelPath, a.Backend)
		if err != nil {
			log.Warn("assistant disabled", "error", err)
			return nil
		}
		log.Info("assistant ready", "backend", "embedded", "model", a.ModelPath)
		return engine
	case a.BaseURL != "":
		log.Info("assistant ready", "backend", "server", "url", a.BaseURL, "model", a.Model)
		return assistant.NewHTTP(assistant.Config{
			BaseURL: a.BaseURL, Model: a.Model, APIKey: a.APIKey,
		})
	}
	return nil
}

// settingsFor loads settings for locale resolution, tolerating failure: a
// settings read that fails should cost the assistant its language, not the
// whole request.
func settingsFor(s *Server, r *http.Request) store.Settings {
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.log.Error("load settings for assistant", "error", err)
	}
	return settings
}
