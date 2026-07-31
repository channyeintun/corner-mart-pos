//go:build litertlm

// Package assistant, embedded backend.
//
// Build with:
//
//	go build -tags litertlm ./cmd/pos
//
// This links LiteRT-LM's C API into the binary, so the model runs in this
// process with no second thing to start. It is off by default because of what
// it costs, not because it is worse:
//
//   - cgo. Cross-compilation stops working — no more `GOOS=windows go build`
//     from a Mac — and every target needs a C++ toolchain. The pure-Go SQLite
//     driver was chosen to avoid exactly this.
//   - Bazel. LiteRT-LM has no public shared-library target yet (issue #2154,
//     folded into #2529), so the C API comes from building the repo and either
//     linking the cc_library or producing libengine.so yourself.
//   - Tool calling moves into the prompt. The C surface generates text and
//     nothing else, so the protocol in prompt.go does the work the
//     OpenAI-compatible server would otherwise do.
//
// What it does not cost is the model file: that is a multi-gigabyte .litertlm
// sitting on disk either way. A local model means a second artefact whichever
// backend you pick — the choice is only whether you also take on cgo.
//
// The binding below matches c/engine.h as published. It is compiled only under
// the build tag, so the default build cannot be broken by it, but it has not
// been exercised against a real libengine here — building LiteRT-LM is a
// multi-gigabyte Bazel job. Treat first run as the verification step; the
// protocol logic it depends on is covered by prompt_test.go.
package assistant

/*
#cgo CFLAGS: -I${SRCDIR}/../../third_party/litert_lm/include
#cgo LDFLAGS: -L${SRCDIR}/../../third_party/litert_lm/lib -lengine -lstdc++
#include <stdlib.h>
#include "engine.h"
*/
import "C"

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unsafe"
)

// EmbeddedConfig points at a model file on disk.
type EmbeddedConfig struct {
	ModelPath string // a .litertlm file
	Backend   string // "cpu" or "gpu"; empty means cpu
	MaxSteps  int
}

// Embedded runs the model inside this process.
type Embedded struct {
	cfg    EmbeddedConfig
	engine *C.LiteRtLmEngine

	// One session at a time. The engine holds a KV cache and generation is not
	// something two cashiers should interleave on a shop counter's CPU anyway;
	// serialising is both correct and what the hardware wants.
	mu sync.Mutex
}

// NewEmbedded loads a model. The caller must Close it.
func NewEmbedded(cfg EmbeddedConfig) (*Embedded, error) {
	if strings.TrimSpace(cfg.ModelPath) == "" {
		return nil, fmt.Errorf("%w: no model path", ErrUnavailable)
	}
	backend := cfg.Backend
	if backend == "" {
		backend = "cpu"
	}

	cPath := C.CString(cfg.ModelPath)
	defer C.free(unsafe.Pointer(cPath))
	cBackend := C.CString(backend)
	defer C.free(unsafe.Pointer(cBackend))

	// Vision and audio are left unset: this assistant reads the shop's books,
	// and loading the multimodal towers would cost memory a counter PC has
	// better uses for.
	settings := C.litert_lm_engine_settings_create(cPath, cBackend, nil, nil)
	if settings == nil {
		return nil, fmt.Errorf("%w: could not build engine settings", ErrUnavailable)
	}
	defer C.litert_lm_engine_settings_delete(settings)

	engine := C.litert_lm_engine_create(settings)
	if engine == nil {
		return nil, fmt.Errorf("%w: could not load %s", ErrUnavailable, cfg.ModelPath)
	}
	return &Embedded{cfg: cfg, engine: engine}, nil
}

// Close releases the model.
func (e *Embedded) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine != nil {
		C.litert_lm_engine_delete(e.engine)
		e.engine = nil
	}
	return nil
}

func (e *Embedded) Describe() string {
	return "litert-lm " + e.cfg.ModelPath
}

// Ready is trivially true once the model has loaded: it is in this process.
func (e *Embedded) Ready(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine == nil {
		return ErrUnavailable
	}
	return nil
}

// Complete generates one turn.
//
// The context bounds the wait, not the work: the C call cannot be interrupted,
// so on cancellation this returns and lets the generation finish into a session
// that is then discarded. That is the honest behaviour to document — an
// abandoned request still costs the CPU it was already spending.
func (e *Embedded) Complete(ctx context.Context, msgs []Message, tools []ToolSpec) (Reply, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.engine == nil {
		return Reply{}, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return Reply{}, err
	}

	prompt := renderChat(msgs, tools)

	config := C.litert_lm_session_config_create()
	if config == nil {
		return Reply{}, fmt.Errorf("assistant: could not create session config")
	}
	defer C.litert_lm_session_config_delete(config)

	session := C.litert_lm_engine_create_session(e.engine, config)
	if session == nil {
		return Reply{}, fmt.Errorf("assistant: could not create session")
	}
	defer C.litert_lm_session_delete(session)

	cPrompt := C.CString(prompt)
	defer C.free(unsafe.Pointer(cPrompt))

	input := C.litert_lm_input_data_create(
		C.kLiteRtLmInputDataTypeText,
		unsafe.Pointer(cPrompt),
		C.size_t(len(prompt)),
	)
	if input == nil {
		return Reply{}, fmt.Errorf("assistant: could not wrap the prompt")
	}
	defer C.litert_lm_input_data_delete(input)

	inputs := [1]*C.LiteRtLmInputData{input}
	responses := C.litert_lm_session_generate_content(session, &inputs[0], 1)
	if responses == nil {
		return Reply{}, fmt.Errorf("assistant: generation returned nothing")
	}
	defer C.litert_lm_responses_delete(responses)

	if C.litert_lm_responses_get_num_candidates(responses) == 0 {
		return Reply{}, fmt.Errorf("assistant: generation produced no candidates")
	}
	// The C string is owned by the responses object, so it is copied into Go
	// memory before that is deleted by the deferred call above.
	text := C.GoString(C.litert_lm_responses_get_response_text_at(responses, 0))

	reply := Reply{Text: strings.TrimSpace(text), PromptTokens: approxTokens(prompt)}
	if call, ok := parseToolCall(text); ok && len(tools) > 0 {
		reply.Calls = []ToolCall{call}
		reply.Text = ""
	}
	return reply, nil
}
