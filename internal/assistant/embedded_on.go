//go:build litertlm

package assistant

// NewEmbeddedEngine loads a .litertlm model into this process.
func NewEmbeddedEngine(modelPath, backend string) (Engine, error) {
	return NewEmbedded(EmbeddedConfig{ModelPath: modelPath, Backend: backend})
}
