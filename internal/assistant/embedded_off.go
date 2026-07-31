//go:build !litertlm

package assistant

import "fmt"

// NewEmbeddedEngine reports why the embedded backend is not present.
//
// The stub exists so that pointing POS_ASSISTANT_MODEL_PATH at a file in a
// default build fails with an explanation rather than being silently ignored.
func NewEmbeddedEngine(modelPath, backend string) (Engine, error) {
	return nil, fmt.Errorf(
		"%w: this binary was built without the embedded runtime. "+
			"Rebuild with `go build -tags litertlm`, or point POS_ASSISTANT_URL at a "+
			"LiteRT-LM CLI server instead", ErrUnavailable)
}
