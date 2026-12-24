package job

import "testing"

// crashingCore dies right after every start.
type crashingCore struct{ restarts int }

func (c *crashingCore) DidXrayCrash() bool     { return true }
func (c *crashingCore) GetXrayResult() string  { return "Failed to start: main: failed to load config" }
func (c *crashingCore) RestartXray(bool) error { c.restarts++; return nil }

// Catches a core that cannot run being started again every two seconds for ever, each time from
// a config built anew out of every client in the database.
func TestACoreThatKeepsDyingIsNotRestartedEveryOtherSecond(t *testing.T) {
	core := &crashingCore{}
	j := NewCheckXrayRunningJob()
	j.core = core
	j.Run()
	if core.restarts != 0 {
		t.Fatal("restarted at the first check: a restart of the panel's own looks like that too")
	}
	for range 30 {
		j.Run()
	}
	if core.restarts != 1 {
		t.Fatalf("%d restarts in 30 checks within a moment, want one at once and the next only after ten seconds", core.restarts)
	}
}
