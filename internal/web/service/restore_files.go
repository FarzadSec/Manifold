package service

import (
	"bytes"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/crypto/nodetoken"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// restoreRoots are where a restore may write a certificate or key: the panel's own folder, its certificate
// store among it, and where 3x-ui's acme script and certbot keep theirs. System trust stores are not among them.
func restoreRoots() []string {
	return []string{config.GetDBFolderPath(), "/root/cert", "/etc/letsencrypt"}
}

var restorableExtensions = []string{".pem", ".crt", ".cer", ".key"}

var restorableBlocks = map[string]bool{
	"CERTIFICATE": true, "PRIVATE KEY": true, "RSA PRIVATE KEY": true, "EC PRIVATE KEY": true, "EC PARAMETERS": true,
}

// certificatePEM reports whether data is certificates and keys in PEM and nothing else, and whether it holds a key.
func certificatePEM(data []byte) (ok, key bool) {
	rest := bytes.TrimSpace(data)
	if len(rest) == 0 {
		return false, false
	}
	for len(rest) > 0 {
		if !bytes.HasPrefix(rest, []byte("-----BEGIN ")) {
			return false, false
		}
		block, next := pem.Decode(rest)
		if block == nil || len(block.Headers) > 0 || !restorableBlocks[block.Type] {
			return false, false
		}
		key = key || strings.HasSuffix(block.Type, "PRIVATE KEY")
		rest = bytes.TrimSpace(next)
	}
	return true, key
}

// certificatePaths are the certificate and key files a panel's settings and inbounds name.
func certificatePaths(settings map[string]string, inbounds []model.Inbound) map[string]bool {
	paths := map[string]bool{}
	for _, key := range []string{"webCertFile", "webKeyFile", "subCertFile", "subKeyFile"} {
		if v := strings.TrimSpace(settings[key]); filepath.IsAbs(v) {
			paths[filepath.Clean(v)] = true
		}
	}
	collectPaths(settings["xrayTemplateConfig"], paths)
	for _, ib := range inbounds {
		collectPaths(ib.StreamSettings, paths)
		collectPaths(ib.Settings, paths)
	}
	return paths
}

// realPath resolves the links of p's deepest existing folder; the part that does not exist yet follows as named.
func realPath(p string) (string, error) {
	existing, missing := p, []string{}
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{resolved}, missing...)...), nil
}

func underRestoreRoot(p string) bool {
	real, err := realPath(p)
	if err != nil {
		return false
	}
	for _, root := range restoreRoots() {
		base, err := realPath(root)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(base, real); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// restoreItem is a backed-up file the restore writes: its staged copy, and where and how on this machine.
type restoreItem struct {
	from string
	file BackupFile
}

// planRestore splits the backup's files into those this machine takes and those it leaves out (P6-01): a
// certificate or key the backup's own database names, under restoreRoots and over nothing but another such
// file, or the node-token key, which goes to this panel's own key file. The mode is the panel's, not the archive's.
func planRestore(u *unpackedBackup, c *backupContents) (take []restoreItem, refused []string) {
	named := certificatePaths(c.settings, c.inbounds)
	for _, f := range u.manifest.Files {
		from := u.filePath(f.Path)
		data, err := os.ReadFile(from)
		if err != nil {
			refused = append(refused, f.Path)
			continue
		}
		if u.manifest.NodeTokenKeyFile != "" && f.Path == u.manifest.NodeTokenKeyFile {
			if _, err := nodetoken.ParseKeyFile(data); err != nil {
				refused = append(refused, f.Path)
				continue
			}
			f.Path, f.Mode = config.GetNodeTokenKeyFile(), 0o600
		} else {
			ok, key := certificatePEM(data)
			if !ok || !named[f.Path] || !slices.Contains(restorableExtensions, strings.ToLower(filepath.Ext(f.Path))) ||
				!underRestoreRoot(f.Path) || !replaceable(f.Path) {
				refused = append(refused, f.Path)
				continue
			}
			f.Mode = 0o644
			if key {
				f.Mode = 0o600
			}
		}
		_, statErr := os.Stat(f.Path)
		f.Exists = statErr == nil
		take = append(take, restoreItem{from: from, file: f})
	}
	return take, refused
}

// replaceable reports whether a restore may write p: nothing is there yet, or a certificate or key is.
func replaceable(p string) bool {
	existing, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return true
	}
	ok, _ := certificatePEM(existing)
	return err == nil && ok
}
