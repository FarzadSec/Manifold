package tunnel

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Programs BackPack v2 runs for its HTTPS transports. It brings none of them.
const (
	HelperXray    = "xray"
	HelperSingBox = "sing-box"
	HelperNaive   = "naive"
)

type helperAsset struct {
	name, sha256 string
	// folder is the archive's top directory, "" for none.
	folder string
}

// helperPin is the one release of a helper BackPack v2.1.0 is made for, with its checksums.
type helperPin struct {
	repo, version string
	assets        map[string]helperAsset
	members       []string
	loader        map[string]string
}

// url is where an asset is published, "" for a server it is not made for.
func (p helperPin) url(asset helperAsset) string {
	if asset.name == "" {
		return ""
	}
	return "https://github.com/" + p.repo + "/releases/download/" + p.version + "/" + asset.name
}

var helperPins = map[string]helperPin{
	HelperXray: {
		repo: "XTLS/Xray-core", version: "v26.3.27", members: []string{"xray"},
		assets: map[string]helperAsset{
			"amd64": {name: "Xray-linux-64.zip", sha256: "23cd9af937744d97776ee35ecad4972cf4b2109d1e0fe6be9930467608f7c8ae"},
			"arm64": {name: "Xray-linux-arm64-v8a.zip", sha256: "4d30283ae614e3057f730f67cd088a42be6fdf91f8639d82cb69e48cde80413c"},
		},
	},
	HelperSingBox: {
		repo: "SagerNet/sing-box", version: "v1.14.2", members: []string{"sing-box", "libcronet.so"},
		assets: map[string]helperAsset{
			"amd64": {name: "sing-box-1.14.2-linux-amd64.tar.gz", folder: "sing-box-1.14.2-linux-amd64/", sha256: "a684484d7477d1437282ee411f4d131d0340aaad60a7868841ebd5d87dd8a0c6"},
			"arm64": {name: "sing-box-1.14.2-linux-arm64.tar.gz", folder: "sing-box-1.14.2-linux-arm64/", sha256: "b43a1fb1bda131c6653576741ce527eb2bdeab7c9308ca90ee8b972abb7e4a7f"},
		},
	},
	HelperNaive: {
		repo: "klzgrad/naiveproxy", version: "v154.0.8037.49-5", members: []string{"naive"},
		assets: map[string]helperAsset{
			"amd64": {name: "naiveproxy-v154.0.8037.49-5-linux-x64.tar.xz", folder: "naiveproxy-v154.0.8037.49-5-linux-x64/", sha256: "80214dfea1767f6ecf63a3a79dc9f48b203460f51abc609357fff48dd5844c7d"},
			"arm64": {name: "naiveproxy-v154.0.8037.49-5-linux-arm64.tar.xz", folder: "naiveproxy-v154.0.8037.49-5-linux-arm64/", sha256: "8f4d917fa39a5d8cf1c17fc12ffd99ba84c015b62b43461d09cc074ca4114d8d"},
		},
		loader: map[string]string{"amd64": "/lib64/ld-linux-x86-64.so.2", "arm64": "/lib/ld-linux-aarch64.so.1"},
	},
}

// HelperArchiveMax bounds a helper's archive, and each file in it.
const HelperArchiveMax = 128 << 20

// HelperStatus is one helper program as this server has it.
type HelperStatus struct {
	Tool      string `json:"tool" example:"xray"`
	Version   string `json:"version" example:"v26.3.27"`
	Archive   string `json:"archive" example:"Xray-linux-64.zip"`
	URL       string `json:"url" example:"https://github.com/XTLS/Xray-core/releases/download/v26.3.27/Xray-linux-64.zip"`
	Arch      string `json:"arch" example:"amd64"`
	Installed bool   `json:"installed" example:"true"`
	// Error is why the last try to fetch it failed, with where to put the archive by hand.
	Error string `json:"error,omitempty" example:""`
}

// helperStore keeps the helper programs in one folder, checked against their pinned sums, and
// fetches a missing one in the background so no tunnel waits for a download.
type helperStore struct {
	dir  func() string
	arch string
	// get opens a release archive; tests serve their own.
	get func(ctx context.Context, url string) (io.ReadCloser, error)

	mu       sync.Mutex
	install  sync.Mutex
	fetching map[string]bool
	failed   map[string]helperFailure
}

type helperFailure struct {
	err error
	at  time.Time
}

// helperRetry is how long a failed download waits: a relay that cannot reach GitHub must not try at every reconcile.
const helperRetry = 10 * time.Minute

var helpers = &helperStore{
	dir:  func() string { return filepath.Join(config.GetBinFolderPath(), "helpers") },
	arch: runtime.GOARCH, get: httpGet, fetching: map[string]bool{}, failed: map[string]helperFailure{},
}

func httpGet(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return resp.Body, nil
}

// HelperFolder is where an admin may put a helper's archive by hand.
func HelperFolder() string {
	dir, err := filepath.Abs(helpers.dir())
	if err != nil {
		return helpers.dir()
	}
	return dir
}

// HelpersFor are the programs an end needs beside BackPack.
func HelpersFor(t Tunnel) []string {
	tr, _ := transportOfV2(t.Settings.Transport)
	if !t.onV2() || t.Kind != KindReverse || !tr.managed() {
		return nil
	}
	if t.Role == RoleServer {
		return []string{tr.helpers[0]}
	}
	return []string{tr.helpers[1]}
}

// Helpers reports every helper on this server.
func Helpers() []HelperStatus {
	out := make([]HelperStatus, 0, len(helperPins))
	for _, tool := range []string{HelperXray, HelperSingBox, HelperNaive} {
		out = append(out, helpers.status(tool))
	}
	return out
}

// InstallHelper installs a helper from an archive handed over by the panel that manages this relay,
// or by an admin; anything but the pinned release for this server is refused.
func InstallHelper(tool string, archive io.Reader) error { return helpers.installFrom(tool, archive) }

// HelperArchive opens the pinned archive of a helper for a server of arch, fetching it first when
// this server does not hold it, to hand it to a relay that cannot reach GitHub.
func HelperArchive(ctx context.Context, tool, arch string) (io.ReadCloser, error) {
	return helpers.archive(ctx, tool, arch)
}

func (h *helperStore) path(tool string) string {
	dir, err := filepath.Abs(h.dir())
	if err != nil {
		dir = h.dir()
	}
	return filepath.Join(dir, tool+"-"+helperPins[tool].version, tool)
}

func (h *helperStore) installed(tool string) bool {
	info, err := os.Stat(h.path(tool))
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}

func (h *helperStore) status(tool string) HelperStatus {
	pin := helperPins[tool]
	st := HelperStatus{Tool: tool, Version: pin.version, Archive: pin.assets[h.arch].name, URL: pin.url(pin.assets[h.arch]), Arch: h.arch, Installed: h.installed(tool)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if f, ok := h.failed[tool]; ok && !st.Installed {
		st.Error = f.err.Error()
	}
	return st
}

// ErrHelperMissing marks an end that waits for a helper program.
var ErrHelperMissing = errors.New("tunnel: a helper program is missing")

// ensure says whether tool can run now, starting its download when it cannot.
func (h *helperStore) ensure(tool string) error {
	if h.installed(tool) {
		return nil
	}
	pin := helperPins[tool]
	asset := pin.assets[h.arch]
	if asset.name == "" {
		return fmt.Errorf("%w: %s is made for amd64 and arm64 servers only; choose another transport", ErrHelperMissing, tool)
	}
	if loader := pin.loader[h.arch]; loader != "" {
		if _, err := os.Stat(loader); err != nil {
			return fmt.Errorf("%w: %s needs glibc, which this server does not have; choose another transport", ErrHelperMissing, tool)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	last, failed := h.failed[tool]
	if !h.fetching[tool] && (!failed || time.Since(last.at) > helperRetry || h.arrivedSince(asset, last.at)) {
		h.fetching[tool] = true
		go h.fetch(tool)
	}
	if failed {
		return fmt.Errorf("%w: %w", ErrHelperMissing, last.err)
	}
	return fmt.Errorf("%w: downloading %s %s", ErrHelperMissing, tool, pin.version)
}

// arrivedSince reports whether an admin put the archive in the folder after the last try.
func (h *helperStore) arrivedSince(asset helperAsset, at time.Time) bool {
	info, err := os.Stat(filepath.Join(h.dir(), asset.name))
	return err == nil && info.ModTime().After(at)
}

func (h *helperStore) fetch(tool string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	archive, err := h.archive(ctx, tool, h.arch)
	if err == nil {
		err = h.installFrom(tool, archive)
		_ = archive.Close()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetching[tool] = false
	if err != nil {
		h.failed[tool] = helperFailure{err: err, at: time.Now()}
		logger.Warning("tunnel: helper ", tool, ": ", err)
		return
	}
	delete(h.failed, tool)
	logger.Info("tunnel: helper ", tool, " ", helperPins[tool].version, " is installed")
}

// archive opens a helper's checked archive, from the folder when it is there and from GitHub otherwise.
func (h *helperStore) archive(ctx context.Context, tool, arch string) (io.ReadCloser, error) {
	pin, ok := helperPins[tool]
	asset := pin.assets[arch]
	if !ok || asset.name == "" {
		return nil, fmt.Errorf("tunnel: there is no %s for %s", tool, arch)
	}
	local := filepath.Join(h.dir(), asset.name)
	if sum, err := fileSum(local); err == nil && sum == asset.sha256 {
		return os.Open(local)
	}
	// Made first, so the folder an admin is told to use is there when the download fails.
	if err := os.MkdirAll(h.dir(), 0o700); err != nil {
		return nil, err
	}
	url := pin.url(asset)
	body, err := h.get(ctx, url)
	if err == nil {
		defer body.Close()
		err = writeChecked(local, body, asset.sha256)
	}
	if err != nil {
		return nil, fmt.Errorf("%s could not be downloaded (%w). Download %s elsewhere and put it in %s on this server", asset.name, err, url, HelperFolder())
	}
	return os.Open(local)
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// writeChecked puts what r gives at path only when it matches sum, so a cut or altered archive leaves nothing.
func writeChecked(path string, r io.Reader, sum string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(r, HelperArchiveMax+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return err
	case n > HelperArchiveMax:
		return errors.New("it is larger than any helper's archive")
	case hex.EncodeToString(hash.Sum(nil)) != sum:
		return errors.New("its checksum is not the pinned release's")
	}
	return os.Rename(tmp.Name(), path)
}

// installFrom unpacks an archive beside the final folder and moves it there whole, then drops the
// archive: a helper is either there and complete or not there.
func (h *helperStore) installFrom(tool string, archive io.Reader) error {
	pin, ok := helperPins[tool]
	asset := pin.assets[h.arch]
	if !ok || asset.name == "" {
		return fmt.Errorf("tunnel: there is no helper %q for this server", tool)
	}
	h.install.Lock()
	defer h.install.Unlock()
	if h.installed(tool) {
		return nil
	}
	if err := os.MkdirAll(h.dir(), 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(h.dir(), ".stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	packed := filepath.Join(stage, asset.name)
	if err := writeChecked(packed, archive, asset.sha256); err != nil {
		return fmt.Errorf("tunnel: %s was refused: %w", asset.name, err)
	}
	out := filepath.Join(stage, "out")
	if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	if err := unpackHelper(packed, asset, pin.members, out); err != nil {
		return fmt.Errorf("tunnel: unpacking %s: %w", asset.name, err)
	}
	final := filepath.Dir(h.path(tool))
	_ = os.RemoveAll(final)
	if err := os.Rename(out, final); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(h.dir(), asset.name))
	h.mu.Lock()
	delete(h.failed, tool)
	h.mu.Unlock()
	return nil
}

// unpackHelper writes the named members of a checked archive into dir, the first as a program.
func unpackHelper(path string, asset helperAsset, members []string, dir string) error {
	found := 0
	take := func(name string, r io.Reader) error {
		i := slices.Index(members, strings.TrimPrefix(name, asset.folder))
		if i < 0 || !strings.HasPrefix(name, asset.folder) {
			return nil
		}
		mode := os.FileMode(0o644)
		if i == 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(filepath.Join(dir, members[i]), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		found++
		_, err = io.Copy(f, io.LimitReader(r, HelperArchiveMax))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		// The service's umask would leave a program nobody may run but root.
		return errors.Join(err, os.Chmod(f.Name(), mode))
	}
	var err error
	if strings.HasSuffix(asset.name, ".zip") {
		err = eachZipped(path, take)
	} else {
		err = eachTarred(path, take)
	}
	if err == nil && found != len(members) {
		err = fmt.Errorf("it lacks some of %s", strings.Join(members, ", "))
	}
	return err
}

func eachZipped(path string, take func(string, io.Reader) error) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if !f.Mode().IsRegular() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		err = take(f.Name, r)
		_ = r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func eachTarred(path string, take func(string, io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var plain io.Reader
	wait := func() error { return nil }
	if strings.HasSuffix(path, ".gz") {
		if plain, err = gzip.NewReader(f); err != nil {
			return err
		}
	} else {
		// Go's library reads no xz; every distribution the installer takes has the tool.
		cmd := exec.CommandContext(ctx, "xz", "-dc")
		cmd.Stdin = f
		if plain, err = cmd.StdoutPipe(); err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("xz-utils is needed to unpack it: %w", err)
		}
		wait = cmd.Wait
	}
	tr := tar.NewReader(plain)
	for {
		head, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil && head.Typeflag == tar.TypeReg {
			err = take(head.Name, tr)
		}
		if err != nil {
			stop()
			_ = wait()
			return err
		}
	}
	_, _ = io.Copy(io.Discard, plain)
	return wait()
}
