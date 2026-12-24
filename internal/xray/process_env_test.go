package xray

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Xray counts nothing of a spliced download until it ends, so the panel starts it without splice;
// an operator who wants the kernel copy back sets the variable for the panel.
func TestXrayStartsWithoutSpliceUnlessTheOperatorSetsIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is Unix-only")
	}
	for _, tc := range []struct{ operator, want string }{{"", "disable"}, {"auto", "auto"}} {
		t.Run("operator="+tc.operator, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XUI_BIN_FOLDER", dir)
			t.Setenv("XUI_LOG_FOLDER", dir)
			t.Setenv("LAB_KEPT", "yes")
			if tc.operator == "" {
				t.Setenv(spliceVariable, "")
				if err := os.Unsetenv(spliceVariable); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv(spliceVariable, tc.operator)
			}
			seen := filepath.Join(dir, "env")
			script := "#!/bin/sh\n[ \"$1\" = -c ] || exit 0\nenv > '" + seen + ".tmp' && mv '" + seen + ".tmp' '" + seen + "'\nexec sleep 5\n"
			if err := os.WriteFile(filepath.Join(dir, GetBinaryName()), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			p := NewTestProcess(&Config{}, filepath.Join(dir, "config.json"))
			if err := p.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.Stop() }()
			var env []byte
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if env, _ = os.ReadFile(seen); len(env) > 0 {
					break
				}
			}
			lines := "\n" + string(env)
			if strings.Count(lines, "\n"+spliceVariable+"=") != 1 || !strings.Contains(lines, "\n"+spliceVariable+"="+tc.want+"\n") {
				t.Fatalf("xray's environment has no single %s=%s:\n%s", spliceVariable, tc.want, env)
			}
			if !strings.Contains(lines, "\nLAB_KEPT=yes\n") {
				t.Fatalf("the panel's own environment did not reach xray:\n%s", env)
			}
		})
	}
}
