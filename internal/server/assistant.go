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

	// A slow model must not hold a request open indefinitely; the operator gets
	// a plain timeout instead of a spinner that never stops.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	agent := &assistant.Agent{Engine: s.assistant, Tools: s.assistantTools}
	answer, err := agent.Run(ctx, history, question)

	entry := assistantExchange{Question: question}
	switch {
	case err == nil:
		entry.Answer = answer.Text
		entry.Trace = answer.Trace
		entry.Stopped = answer.Stopped
	case errors.Is(err, assistant.ErrUnavailable):
		entry.Error = cat.T("assistant.model_unreachable")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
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
	Error    string
	Stopped  string
	Trace    []assistant.Trace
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
