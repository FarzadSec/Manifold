package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"time"
)

// engineSocketDir is where a running BackPack answers for itself, one socket per configuration name.
var engineSocketDir = "/run/backpack"

// engineState is what BackPack v2 says of itself at this moment; its metrics file is up to thirty seconds old.
type engineState struct {
	Connected bool   `json:"connected"`
	Peer      string `json:"peer"`
	BytesIn   uint64 `json:"bytesIn"`
	BytesOut  uint64 `json:"bytesOut"`
}

// askEngine asks the process that runs on a configuration how it is doing.
func askEngine(configPath string) (engineState, error) {
	name := strings.TrimSuffix(filepath.Base(configPath), ".toml")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(engineSocketDir, name+".sock"))
	if err != nil {
		return engineState{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := conn.Write([]byte("{\"op\":\"status\"}\n")); err != nil {
		return engineState{}, err
	}
	var answer struct {
		OK   bool        `json:"ok"`
		Err  string      `json:"err"`
		Body engineState `json:"body"`
	}
	if err := json.NewDecoder(conn).Decode(&answer); err != nil {
		return engineState{}, err
	}
	if !answer.OK {
		return engineState{}, errors.New(answer.Err)
	}
	return answer.Body, nil
}

// linkState is a BackPack process's own account of its tunnel: the metrics file it keeps beside its
// configuration, and for v2 what it answers now. The socket counts a reverse tunnel's bytes only.
func linkState(t Tunnel, configPath string) (snapshot, error) {
	snap, err := readSnapshot(strings.TrimSuffix(configPath, ".toml") + ".metrics.json")
	if !t.onV2() {
		return snap, err
	}
	now, askErr := askEngine(configPath)
	if askErr != nil {
		return snap, err
	}
	snap.Connected, snap.Peer = &now.Connected, now.Peer
	if t.Kind == KindReverse {
		snap.BytesIn, snap.BytesOut = now.BytesIn, now.BytesOut
	}
	return snap, nil
}
