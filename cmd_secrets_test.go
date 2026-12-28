package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// TestCommandLine is the panel's own program when runCommand starts it, and no test otherwise.
func TestCommandLine(t *testing.T) {
	args := os.Getenv("MANIFOLD_TEST_ARGS")
	if args == "" {
		t.Skip("runs only as the program of another test")
	}
	os.Args = append([]string{"manifold"}, strings.Fields(args)...)
	main()
	os.Exit(0)
}

func runCommand(t *testing.T, args string, env ...string) string {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestCommandLine$")
	cmd.Env = append(append(os.Environ(), "MANIFOLD_TEST_ARGS="+args), env...)
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// A password on a command line is there for every user of the server to read, so the scripts give it by a
// variable; one that is set while only the port is changed must not touch the login.
func TestPanelPasswordComesFromTheEnvironment(t *testing.T) {
	newTokenCLIEnv(t)
	if err := database.CloseDB(); err != nil {
		t.Fatal(err)
	}
	const env = "MANIFOLD_PANEL_PASSWORD=from-the-environment"
	if out := runCommand(t, "setting -username alice", env); !strings.Contains(out, "Username and password updated successfully") {
		t.Fatalf("setting the login said %q", out)
	}
	if out := runCommand(t, "setting -port 20530", "MANIFOLD_PANEL_PASSWORD=another"); strings.Contains(out, "password") {
		t.Fatalf("changing the port said %q", out)
	}
	if err := database.InitDB(config.GetDBPath()); err != nil {
		t.Fatal(err)
	}
	user, err := (&panel.UserService{}).CheckUser("alice", "from-the-environment", "")
	if err != nil || user == nil {
		t.Fatalf("the login given by the environment is not the panel's: %v, %v", user, err)
	}
}

func TestMigrateDsnComesFromTheEnvironment(t *testing.T) {
	newTokenCLIEnv(t)
	out := runCommand(t, "migrate-db", "MANIFOLD_MIGRATE_DSN=postgres://panel:pw@127.0.0.1:1/manifold?sslmode=disable&connect_timeout=2")
	if !strings.Contains(out, "migration failed:") || !strings.Contains(out, "127.0.0.1") {
		t.Fatalf("the copy did not go to the server the environment names: %q", out)
	}
	if out := runCommand(t, "migrate-db"); !strings.Contains(out, "nothing to do") {
		t.Fatalf("without a destination the command said %q", out)
	}
}
