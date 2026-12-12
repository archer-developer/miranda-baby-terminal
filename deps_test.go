// Package deps_test guards the no-LLM rule (spec C9, S-23): the terminal's
// module graph must contain no miranda-llm and no LLM SDK. It lives at the
// repo root so `go list -deps ./...` covers every package, tests included.
package deps_test

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModuleGraphHasNoLLM(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "./...").CombinedOutput()
	require.NoError(t, err, "go list -deps: %s", out)

	for _, banned := range []string{
		"miranda-llm",
		"anthropic-sdk-go",
		"openai-go",
		"langchaingo",
		"generative-ai-go",
		"ollama",
	} {
		assert.NotContains(t, string(out), banned, "C9: the terminal is fully deterministic, no LLM in the module graph")
	}
}
