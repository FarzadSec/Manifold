package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/crypto/nodetoken"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func pemOf(blockType, body string) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: []byte(body)}))
}

// hostileBackup is a full backup whose own database names every file it carries as a certificate,
// the way an archive edited on its storage would: only its manifest and files decide the rest.
func hostileBackup(t *testing.T, files map[string]string, modes map[string]uint32) []byte {
	t.Helper()
	var certs []map[string]string
	for p := range files {
		certs = append(certs, map[string]string{"certificateFile": p, "keyFile": p})
	}
	stream, _ := json.Marshal(map[string]any{"security": "tls", "tlsSettings": map[string]any{"certificates": certs}})
	seedInboundConflict(t, "tls", "", 47300, model.VLESS, string(stream), `{"clients":[],"decryption":"none"}`)
	dbBytes, err := (&ServerService{}).GetDb()
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]string{"database.db": string(dbBytes)}
	manifest := BackupManifest{Format: backupFormat, Version: backupVersion}
	for p, body := range files {
		sum := sha256.Sum256([]byte(body))
		mode := modes[p]
		if mode == 0 {
			mode = 0o600
		}
		manifest.Files = append(manifest.Files, BackupFile{Path: p, Mode: mode, SHA256: hex.EncodeToString(sum[:])})
		entries["files"+p] = body
	}
	raw, _ := json.Marshal(manifest)
	entries["manifest.json"] = string(raw)
	if err := database.GetDB().Where("tag = ?", "tls").Delete(&model.Inbound{}).Error; err != nil {
		t.Fatal(err)
	}
	return tarGz(t, entries)
}

// P6-01: the restore wrote each manifest entry to the absolute path it named, with the mode it
// named, so a backup edited on its storage put a cron job or a binary anywhere on the server as root.
func TestRestoreWritesOnlyCertificatesAndKeysWhereThePanelKeepsThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes and absolute roots are POSIX")
	}
	openBackupTestPanel(t, "sqlite")
	panelDir := config.GetDBFolderPath()
	elsewhere := t.TempDir()
	cert := filepath.Join(panelDir, "certs", "example.com", "fullchain.pem")
	key := filepath.Join(panelDir, "certs", "example.com", "privkey.pem")
	cron := filepath.Join(elsewhere, "cron.d", "manifold.pem")
	notPEM := filepath.Join(panelDir, "certs", "job.pem")
	script := filepath.Join(panelDir, "certs", "hook.sh")
	clobbered := filepath.Join(panelDir, "notes.pem")
	if err := os.WriteFile(clobbered, []byte("this server's own file"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := []string{cron, notPEM, script, clobbered}
	archive := hostileBackup(t, map[string]string{
		cert:      pemOf("CERTIFICATE", "chain"),
		key:       pemOf("PRIVATE KEY", "key"),
		cron:      pemOf("CERTIFICATE", "anywhere"),
		notPEM:    "* * * * * root reboot\n",
		script:    pemOf("CERTIFICATE", "run me"),
		clobbered: pemOf("CERTIFICATE", "over it"),
	}, map[string]uint32{cert: 0o777, key: 0o777})

	report, err := (&ServerService{}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true, Offline: true})
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, i := range report.Issues {
		if i.Code == "fileRefused" {
			named[i.Params["path"]] = true
		}
	}
	for _, p := range refused {
		if !named[p] {
			t.Errorf("the report does not say %s was left out: %+v", p, report.Issues)
		}
	}
	for _, p := range []string{cron, notPEM, script} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("the restore wrote %s", p)
		}
	}
	if got, _ := os.ReadFile(clobbered); string(got) != "this server's own file" {
		t.Errorf("%s now holds %q", clobbered, got)
	}
	for p, want := range map[string]os.FileMode{cert: 0o644, key: 0o600} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, mode %v, want %v", p, err, info, want)
		}
	}
	if len(report.Files) != 2 {
		t.Errorf("the report lists %+v as restored, want the certificate and key alone", report.Files)
	}
}

// P6-01: a manifest path that climbs out of where it points also reads a file of this server.
func TestUnpackBackupRefusesAPathThatClimbs(t *testing.T) {
	openBackupTestPanel(t, "sqlite")
	climbing := "/etc/manifold/../shadow"
	sum := sha256.Sum256([]byte("x"))
	raw, _ := json.Marshal(BackupManifest{Format: backupFormat, Version: backupVersion, Files: []BackupFile{{Path: climbing, SHA256: hex.EncodeToString(sum[:])}}})
	_, err := unpackBackup(bytes.NewReader(tarGz(t, map[string]string{"manifest.json": string(raw), "database.db": "x", "files/etc/shadow": "x"})))
	if err == nil || !strings.Contains(err.Error(), "never writes") {
		t.Fatalf("error = %v", err)
	}
}

// P6-06: the archive's own spelling of the mode went into the file systemd reads at every start;
// only the parsed word may, and nothing that could end a line.
func TestRestoredNodeTokenModeIsWrittenInThePanelsOwnWords(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "manifold")
	if err := os.WriteFile(envFile, []byte("MANIFOLD_DB_TYPE=sqlite\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setEnvFileValue(envFile, "NODE_TOKEN_ENCRYPTION", "off\nXUI_BIN_FOLDER=/tmp/evil"); err == nil {
		t.Fatal("a value with a line break was written")
	}
	if env, _ := os.ReadFile(envFile); string(env) != "MANIFOLD_DB_TYPE=sqlite\n" {
		t.Fatalf("service environment = %q after a refused value", env)
	}

	keyFile := filepath.Join(t.TempDir(), "node_token_key.json")
	key := strings.Repeat("A", 43) + "="
	if err := os.WriteFile(keyFile, []byte(`{"active":"k1","keys":{"k1":"`+key+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_NODE_TOKEN_KEY_FILE", keyFile)
	t.Setenv("NODE_TOKEN_ENCRYPTION", "")
	prevEnv := serviceEnvFile
	serviceEnvFile = func() string { return envFile }
	t.Cleanup(func() { serviceEnvFile = prevEnv })
	useNodeTokenCodec(t, nodetoken.ModeOff, nil)
	if err := adoptNodeTokenEncryption(BackupManifest{NodeTokenEncryption: "  REQUIRED  "}); err != nil {
		t.Fatal(err)
	}
	if env, _ := os.ReadFile(envFile); string(env) != "MANIFOLD_DB_TYPE=sqlite\nNODE_TOKEN_ENCRYPTION=required\n" {
		t.Fatalf("service environment = %q", env)
	}
	if got := os.Getenv("NODE_TOKEN_ENCRYPTION"); got != "required" {
		t.Fatalf("NODE_TOKEN_ENCRYPTION = %q", got)
	}
}
