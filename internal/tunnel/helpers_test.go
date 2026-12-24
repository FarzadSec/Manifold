package tunnel

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tarOf(t *testing.T, folder string, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, body := range members {
		if err := w.WriteHeader(&tar.Header{Name: folder + name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = w.Close()
	return buf.Bytes()
}

func gzipped(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(raw)
	_ = w.Close()
	return buf.Bytes()
}

func zipped(t *testing.T, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range members {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte(body))
	}
	_ = w.Close()
	return buf.Bytes()
}

func xzipped(t *testing.T, raw []byte) []byte {
	t.Helper()
	cmd := exec.Command("xz", "-c")
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("xz: %v", err)
	}
	return out
}

// pinHelper makes tool's pinned release the given archive for the rest of the test.
func pinHelper(t *testing.T, tool, name, folder string, archive []byte, members ...string) *helperStore {
	t.Helper()
	was := helperPins[tool]
	sum := sha256.Sum256(archive)
	helperPins[tool] = helperPin{repo: "a/b", version: "v1", members: members, assets: map[string]helperAsset{
		"amd64": {name: name, folder: folder, sha256: hex.EncodeToString(sum[:])},
	}}
	dir := filepath.Join(t.TempDir(), "helpers")
	h := &helperStore{
		dir: func() string { return dir }, arch: "amd64", fetching: map[string]bool{}, failed: map[string]helperFailure{},
		get: func(context.Context, string) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(archive)), nil
		},
	}
	// A fetch ends under the store's lock, with a last look at the pin.
	t.Cleanup(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		helperPins[tool] = was
	})
	return h
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

// Each helper comes in another sort of archive, and BackPack starts none that is not complete.
func TestAHelperIsFetchedCheckedAndUnpackedWithWhatItLoads(t *testing.T) {
	both := map[string]string{"tool": "#!/bin/sh\n", "libcronet.so": "library", "README": "not wanted"}
	for name, archive := range map[string][]byte{
		"tool.zip":    zipped(t, both),
		"tool.tar.gz": gzipped(t, tarOf(t, "tool-1/", both)),
		"tool.tar.xz": xzipped(t, tarOf(t, "tool-1/", both)),
	} {
		t.Run(name, func(t *testing.T) {
			folder := "tool-1/"
			if strings.HasSuffix(name, ".zip") {
				folder = ""
			}
			h := pinHelper(t, HelperXray, name, folder, archive, "tool", "libcronet.so")
			if err := h.ensure(HelperXray); !errors.Is(err, ErrHelperMissing) || !strings.Contains(err.Error(), "downloading") {
				t.Fatalf("a helper that is not there yet: %v", err)
			}
			final := filepath.Dir(h.path(HelperXray))
			waitFor(t, "the install", func() bool { _, err := os.Stat(final); return err == nil })
			info, err := os.Stat(filepath.Join(final, "tool"))
			if err != nil || info.Mode().Perm() != 0o755 {
				t.Fatalf("the program: %v %v", info, err)
			}
			if raw, err := os.ReadFile(filepath.Join(final, "libcronet.so")); err != nil || string(raw) != "library" {
				t.Fatalf("what it loads: %q %v", raw, err)
			}
			if _, err := os.Stat(filepath.Join(final, "README")); err == nil {
				t.Fatal("a file that is no part of the helper was unpacked")
			}
		})
	}
}

// A relay in Iran cannot reach GitHub: the admin has to be told what to put where, the panel must not
// try again at every reconcile, and the archive put there must be taken without a restart.
func TestAHelperThatCannotBeFetchedSaysWhatToDoAndTakesTheArchiveByHand(t *testing.T) {
	archive := zipped(t, map[string]string{"xray": "#!/bin/sh\n"})
	h := pinHelper(t, HelperXray, "Xray-linux-64.zip", "", archive, "xray")
	tries := 0
	h.get = func(context.Context, string) (io.ReadCloser, error) { tries++; return nil, errors.New("no route") }
	failed := func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.failed[HelperXray].err != nil && !h.fetching[HelperXray]
	}
	_ = h.ensure(HelperXray)
	waitFor(t, "the failed download", failed)
	for range 3 {
		err := h.ensure(HelperXray)
		for _, want := range []string{"no route", "Xray-linux-64.zip", h.dir()} {
			if err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), HelperFolder(), h.dir()), want) {
				t.Fatalf("the reason %v does not name %q", err, want)
			}
		}
	}
	if tries != 1 {
		t.Fatalf("it was fetched %d times within the wait", tries)
	}
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(h.dir(), "Xray-linux-64.zip"), archive, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = h.ensure(HelperXray)
	waitFor(t, "taking the archive from the folder", func() bool { return h.installed(HelperXray) })
	if err := h.ensure(HelperXray); err != nil {
		t.Fatal(err)
	}
}

// Whoever holds a relay's token can send it a helper, which then runs as root there.
func TestAnArchiveThatIsNotThePinnedReleaseIsRefused(t *testing.T) {
	good := zipped(t, map[string]string{"xray": "#!/bin/sh\n"})
	h := pinHelper(t, HelperXray, "Xray-linux-64.zip", "", good, "xray")
	evil := zipped(t, map[string]string{"xray": "#!/bin/sh\necho mine\n"})
	if err := h.installFrom(HelperXray, bytes.NewReader(evil)); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("got %v", err)
	}
	if err := h.installFrom("sh", bytes.NewReader(good)); err == nil {
		t.Fatal("a helper nobody pinned was taken")
	}
	left, _ := filepath.Glob(filepath.Join(h.dir(), "*"))
	hidden, _ := filepath.Glob(filepath.Join(h.dir(), ".*-*"))
	if h.installed(HelperXray) || len(left)+len(hidden) != 0 {
		t.Fatalf("something of it stayed: %v %v", left, hidden)
	}
	if err := h.installFrom(HelperXray, bytes.NewReader(good)); err != nil || !h.installed(HelperXray) {
		t.Fatalf("the pinned one was not taken: %v", err)
	}
}
