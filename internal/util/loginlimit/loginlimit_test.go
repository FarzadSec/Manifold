package loginlimit

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoginLimiterBoundsMemoryUnderUsernameFlood(t *testing.T) {
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	for i := range loginLimitMaxRecords + 100 {
		limiter.RegisterFailure("1.2.3.4", "user-"+strconv.Itoa(i))
	}

	limiter.mu.Lock()
	n := len(limiter.attempts)
	limiter.mu.Unlock()

	if n > loginLimitMaxRecords {
		t.Fatalf("attempts map grew to %d, exceeding the %d ceiling under a username flood", n, loginLimitMaxRecords)
	}
}

func TestLoginLimiterEvictionSparesActiveBlocks(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	limiter.mu.Lock()
	for i := range loginLimitMaxRecords - 1 {
		limiter.attempts["victim-"+strconv.Itoa(i)] = &loginLimitRecord{blockedUntil: now.Add(10 * time.Minute)}
	}
	limiter.attempts["filler"] = &loginLimitRecord{failures: []time.Time{now}}
	limiter.mu.Unlock()

	if _, blocked := limiter.RegisterFailure("9.9.9.9", "newcomer"); blocked {
		t.Fatal("the eviction-triggering failure itself should not be blocked yet")
	}

	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	survivors := 0
	for key, record := range limiter.attempts {
		if strings.HasPrefix(key, "victim-") && now.Before(record.blockedUntil) {
			survivors++
		}
	}
	if survivors != loginLimitMaxRecords-1 {
		t.Fatalf("eviction under a full map dropped an actively-blocked record: %d/%d victims survived", survivors, loginLimitMaxRecords-1)
	}
}

func TestLoginLimiterBlocksAfterConfiguredFailures(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	for i := range 4 {
		if _, blocked := limiter.RegisterFailure("192.0.2.10", "Admin"); blocked {
			t.Fatalf("failure %d should not block yet", i+1)
		}
		if _, ok := limiter.Allow("192.0.2.10", "admin"); !ok {
			t.Fatalf("failure %d should still allow login attempts", i+1)
		}
	}

	blockedUntil, blocked := limiter.RegisterFailure("192.0.2.10", "ADMIN")
	if !blocked {
		t.Fatal("fifth failure should start cooldown")
	}
	if want := now.Add(15 * time.Minute); !blockedUntil.Equal(want) {
		t.Fatalf("blocked until %s, want %s", blockedUntil, want)
	}
	if _, ok := limiter.Allow("192.0.2.10", "admin"); ok {
		t.Fatal("login should be blocked during cooldown")
	}

	now = blockedUntil
	if _, ok := limiter.Allow("192.0.2.10", "admin"); !ok {
		t.Fatal("login should be allowed after cooldown")
	}
}

func TestLoginLimiterPrunesOldFailuresAndResetsOnSuccess(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	for range 4 {
		limiter.RegisterFailure("192.0.2.10", "admin")
	}
	now = now.Add(6 * time.Minute)
	if _, blocked := limiter.RegisterFailure("192.0.2.10", "admin"); blocked {
		t.Fatal("old failures should be pruned outside the rolling window")
	}

	limiter.RegisterSuccess("192.0.2.10", "admin")
	for i := range 4 {
		if _, blocked := limiter.RegisterFailure("192.0.2.10", "admin"); blocked {
			t.Fatalf("success should reset previous failures; failure %d blocked", i+1)
		}
	}
}

func TestLoginLimiterSeparatesIPAndUsername(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	for range 5 {
		limiter.RegisterFailure("192.0.2.10", "admin")
	}
	if _, ok := limiter.Allow("192.0.2.11", "admin"); !ok {
		t.Fatal("different IP should not be blocked")
	}
	if _, ok := limiter.Allow("192.0.2.10", "other-admin"); !ok {
		t.Fatal("different username should not be blocked")
	}
}

// Without a per-address bound, one address can fill the table with its own blocked
// records and evict the record holding its admin failures, resetting the count.
func TestLoginLimiterBlocksAnAddressSpreadingFailuresOverUsernames(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	for i := range 5 * loginLimitIPFactor {
		if _, ok := limiter.Allow("192.0.2.10", "decoy-"+strconv.Itoa(i)); !ok {
			t.Fatalf("attempt %d refused before the address limit", i+1)
		}
		limiter.RegisterFailure("192.0.2.10", "decoy-"+strconv.Itoa(i))
	}
	if _, ok := limiter.Allow("192.0.2.10", "admin"); ok {
		t.Fatal("an address past its failure budget may still try the admin account")
	}
	if _, ok := limiter.Allow("192.0.2.11", "admin"); !ok {
		t.Fatal("another address was blocked too")
	}
}

// The count must cover attempts admitted and still being checked: bcrypt is slow, and
// a burst sent at once would otherwise all pass before the first failure is recorded.
func TestLoginLimiterCountsAttemptsStillBeingChecked(t *testing.T) {
	now := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	limiter.now = func() time.Time { return now }

	for i := range 5 {
		if _, ok := limiter.Allow("192.0.2.10", "admin"); !ok {
			t.Fatalf("attempt %d of a burst refused", i+1)
		}
	}
	if _, ok := limiter.Allow("192.0.2.10", "admin"); ok {
		t.Fatal("a sixth concurrent attempt was admitted")
	}
	now = now.Add(20 * time.Minute)
	if _, ok := limiter.Allow("192.0.2.10", "admin"); !ok {
		t.Fatal("attempts that never reported back still block after the window and cooldown")
	}
}

// One IPv6 line holds a whole /64, so counting its addresses one by one gives a guesser as many
// budgets as it wants; the same line written another way is no second one either.
func TestLoginLimiterCountsAnIPv6LineOnce(t *testing.T) {
	limiter := New(5, 5*time.Minute, 15*time.Minute)
	for i := range 5 {
		addr := "2001:db8:1:2::" + strconv.Itoa(i+1)
		if _, ok := limiter.Allow(addr, "admin"); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
		limiter.RegisterFailure(addr, "admin")
	}
	if _, ok := limiter.Allow("2001:db8:1:2:ffff::9", "admin"); ok {
		t.Fatal("another address of the same /64 has a budget of its own")
	}
	if _, ok := limiter.Allow("2001:db8:1:3::1", "admin"); !ok {
		t.Fatal("the neighbouring /64 is blocked too")
	}
	for range 5 {
		limiter.RegisterFailure("::ffff:192.0.2.10", "admin")
	}
	if _, ok := limiter.Allow("192.0.2.10", "admin"); ok {
		t.Fatal("an IPv4 address written as IPv6 has a second budget")
	}
	if _, ok := limiter.Allow("192.0.2.11", "admin"); !ok {
		t.Fatal("IPv4 addresses are no longer counted one by one")
	}
}
