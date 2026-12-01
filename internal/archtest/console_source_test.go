package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Reuse the Console's TypeScript parser when its dependencies are installed.
// Console CI runs the same suite directly as a required step.
func TestConsoleSourceGuardrails(t *testing.T) {
	typescript := filepath.Join("..", "..", "console", "node_modules", "typescript", "package.json")
	if _, err := os.Stat(typescript); err != nil {
		if os.IsNotExist(err) {
			t.Skip("Console dependencies absent; run pnpm --dir console install --frozen-lockfile")
		}
		t.Fatal(err)
	}
	const script = "console_source.test.cjs"
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("node", "--test", script).CombinedOutput()
	if err != nil {
		t.Fatalf("Console source guardrails: %v\n%s", err, output)
	}
	t.Logf("\n%s", output)
}
