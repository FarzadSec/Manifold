package tunnel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// pckLockDir is where BackPack v2 keeps the lock of each tunnel whose TCP segments it crafts itself.
var pckLockDir = "/run/backpack-pck"

// crafts reports whether an end of BackPack v1 captures packets, as its pck and sni do.
func (t Tunnel) crafts() bool {
	switch t.Protocol() {
	case "reverse:pck", "l3:pck", "l3:sni":
		return t.OnV1()
	}
	return false
}

// claimPck takes the lock v2 would hold for this token's tunnel, for a v1 process that knows of none:
// while one captures packets without it, v2 starts no pck or sni tunnel anywhere on the server.
func claimPck(token string) (*os.File, error) {
	ns, err := os.Stat("/proc/self/ns/net")
	if err != nil {
		return nil, err
	}
	st, ok := ns.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("tunnel: no inode for the network namespace")
	}
	if err := os.MkdirAll(pckLockDir, 0o755); err != nil {
		return nil, err
	}
	id := sha256.Sum256([]byte("backpack-pck-v1:" + token))
	path := filepath.Join(pckLockDir, fmt.Sprintf("%d-%s.lock", st.Ino, hex.EncodeToString(id[:4])))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("tunnel: another BackPack runs a tunnel with this secret: %w", err)
	}
	return f, nil
}
