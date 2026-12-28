package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/crypto/nodetoken"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/l2tp"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/wgquick"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// vpnPanelState is what users of the native VPN inbounds depend on: the
// server keys their profiles pin, their own keys and logins, and the links.
type vpnPanelState struct {
	OpenVPN   map[string]openvpn.Instance
	WireGuard map[string]wgquick.Instance
	L2TP      map[string]l2tp.Instance
	Clients   map[string]model.ClientRecord
	Links     []string
	Traffic   map[string]int64
}

func readVPNPanelState(t *testing.T) vpnPanelState {
	t.Helper()
	db := database.GetDB()
	var inbounds []model.Inbound
	if err := db.Order("id").Find(&inbounds).Error; err != nil {
		t.Fatal(err)
	}
	st := vpnPanelState{OpenVPN: map[string]openvpn.Instance{}, WireGuard: map[string]wgquick.Instance{}, L2TP: map[string]l2tp.Instance{}, Clients: map[string]model.ClientRecord{}, Traffic: map[string]int64{}}
	tags := map[int]string{}
	for i := range inbounds {
		ib := &inbounds[i]
		tags[ib.Id] = ib.Tag
		if inst, ok := openvpn.InstanceFromInbound(ib); ok {
			st.OpenVPN[ib.Tag] = inst
		}
		if inst, ok := wgquick.InstanceFromInbound(ib); ok {
			st.WireGuard[ib.Tag] = inst
		}
		if inst, ok := l2tp.InstanceFromInbound(ib); ok {
			st.L2TP[ib.Tag] = inst
		}
	}
	var clients []model.ClientRecord
	if err := db.Find(&clients).Error; err != nil {
		t.Fatal(err)
	}
	ids := map[int]string{}
	for _, c := range clients {
		ids[c.Id] = c.Email
		c.Id, c.CreatedAt, c.UpdatedAt = 0, 0, 0
		st.Clients[c.Email] = c
	}
	var links []model.ClientInbound
	if err := db.Find(&links).Error; err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		st.Links = append(st.Links, ids[l.ClientId]+"@"+tags[l.InboundId])
	}
	slices.Sort(st.Links)
	var traffic []xray.ClientTraffic
	if err := db.Find(&traffic).Error; err != nil {
		t.Fatal(err)
	}
	for _, tr := range traffic {
		st.Traffic[tr.Email] = tr.Up + tr.Down
	}
	return st
}

func seedVPNPanel(t *testing.T) {
	t.Helper()
	openvpnInstalled(t, true)
	inbounds := &InboundService{}
	if _, _, err := inbounds.AddInbound(&model.Inbound{
		UserId: 1, Remark: "ovpn", Enable: true, Port: 47110, Protocol: model.OpenVPN, Tag: "inbound-47110",
		Settings: `{"server":{"proto":"udp"},"clients":[{"email":"ovpn-alice","enable":true},{"email":"ovpn-bob","enable":true}]}`,
	}); err != nil {
		t.Fatalf("add OpenVPN inbound: %v", err)
	}
	wg, _, err := inbounds.AddInbound(&model.Inbound{
		UserId: 1, Remark: "wg", Enable: true, Port: 51820, Protocol: model.WireGuard, Tag: "inbound-51820",
		Settings: wgServerSettings(),
	})
	if err != nil {
		t.Fatalf("add WireGuard inbound: %v", err)
	}
	add := &model.Inbound{Id: wg.Id, Protocol: model.WireGuard, Settings: clientsSettings(t, []model.Client{
		{Email: "wg-carol", Enable: true}, {Email: "wg-dave", Enable: true},
	})}
	if _, err := (&ClientService{}).AddInboundClient(inbounds, add); err != nil {
		t.Fatalf("add WireGuard clients: %v", err)
	}
	l2tpPrograms(t)
	if _, _, err := inbounds.AddInbound(&model.Inbound{
		UserId: 1, Remark: "l2tp", Enable: true, Port: l2tp.Port, Protocol: model.L2TP, Tag: "inbound-1701",
		Settings: `{"clients":[{"email":"l2tp-erin","enable":true}]}`,
	}); err != nil {
		t.Fatalf("add L2TP inbound: %v", err)
	}
	var ids []int
	if err := database.GetDB().Model(&model.Inbound{}).Order("id").Pluck("id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	createOn(t, &ClientService{}, inbounds, "everywhere", ids...)
	if err := database.GetDB().Model(&xray.ClientTraffic{}).Where("email = ?", "wg-carol").Updates(map[string]any{"up": 1000, "down": 2000}).Error; err != nil {
		t.Fatal(err)
	}
}

func assertVPNPanelState(t *testing.T, got, want vpnPanelState) {
	t.Helper()
	if len(want.OpenVPN) != 1 || len(want.WireGuard) != 1 || len(want.L2TP) != 1 || len(want.Clients) != 6 || len(want.Links) != 8 {
		t.Fatalf("the seeded panel is not what the test needs: %d OpenVPN, %d WireGuard, %d L2TP, %d clients, links %v", len(want.OpenVPN), len(want.WireGuard), len(want.L2TP), len(want.Clients), want.Links)
	}
	for tag, inst := range want.OpenVPN {
		g, ok := got.OpenVPN[tag]
		if !ok {
			t.Fatalf("OpenVPN inbound %s is not served after the restore", tag)
		}
		if g.CACert != inst.CACert || g.ServerKey != inst.ServerKey || g.TLSCryptKey != inst.TLSCryptKey || !slices.Equal(g.Users, inst.Users) {
			t.Fatalf("OpenVPN inbound %s came back with other keys or users: users %v, want %v", tag, g.Users, inst.Users)
		}
	}
	for tag, inst := range want.WireGuard {
		g, ok := got.WireGuard[tag]
		if !ok {
			t.Fatalf("WireGuard inbound %s is not served after the restore", tag)
		}
		gotPeers, _ := json.Marshal(g.Peers)
		wantPeers, _ := json.Marshal(inst.Peers)
		if g.PrivateKey != inst.PrivateKey || !bytes.Equal(gotPeers, wantPeers) {
			t.Fatalf("WireGuard inbound %s came back with other keys or peers:\n got %s\nwant %s", tag, gotPeers, wantPeers)
		}
	}
	for tag, inst := range want.L2TP {
		g, ok := got.L2TP[tag]
		if !ok || g.PSK != inst.PSK || !slices.Equal(g.Users, inst.Users) {
			t.Fatalf("L2TP inbound %s came back as %+v, want %+v", tag, g, inst)
		}
	}
	for email, c := range want.Clients {
		g, ok := got.Clients[email]
		if !ok {
			t.Fatalf("client %s is missing after the restore", email)
		}
		if g.Password != c.Password || g.PrivateKey != c.PrivateKey || g.PublicKey != c.PublicKey || g.PreSharedKey != c.PreSharedKey || g.AllowedIPs != c.AllowedIPs {
			t.Fatalf("client %s came back with other credentials: %+v, want %+v", email, g, c)
		}
	}
	if !slices.Equal(got.Links, want.Links) {
		t.Fatalf("client links = %v, want %v", got.Links, want.Links)
	}
	if got.Traffic["wg-carol"] != 3000 {
		t.Fatalf("wg-carol's traffic = %d, want 3000", got.Traffic["wg-carol"])
	}
}

// openBackupTestPanel gives the test a fresh, empty panel database of kind.
func openBackupTestPanel(t *testing.T, kind string) {
	t.Helper()
	restoreFollowUps.Wait()
	t.Cleanup(restoreFollowUps.Wait)
	_ = database.CloseDB()
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	if kind == "sqlite" {
		t.Setenv("XUI_DB_TYPE", "sqlite")
		t.Setenv("XUI_DB_DSN", "")
		dbtest.InitDB(t, config.GetDBPath())
		return
	}
	dsn := strings.TrimSpace(os.Getenv("XUI_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("set XUI_TEST_PG_DSN to run backups of a PostgreSQL panel")
	}
	sqliteImportPostgresDestination(t, dsn)
	if err := database.GetDB().Where("id = ?", 101).Delete(&model.User{}).Error; err != nil {
		t.Fatal(err)
	}
}

// A full backup restored on a fresh server must bring back every OpenVPN and
// WireGuard inbound and user with the keys the users' profiles already hold.
func TestFullBackupRestoresOpenVPNAndWireGuardOnAFreshServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the core executable fixture requires a POSIX environment")
	}
	for _, source := range []string{"sqlite", "postgres"} {
		for _, target := range []string{"sqlite", "postgres"} {
			t.Run(source+"_to_"+target, func(t *testing.T) {
				openBackupTestPanel(t, source)
				seedVPNPanel(t)
				want := readVPNPanelState(t)
				archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
				if err != nil {
					t.Fatal(err)
				}

				openBackupTestPanel(t, target)
				sqliteImportTestCore(t)
				report, err := (&ServerService{cachedIPv4: oldServerIP}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true})
				if err != nil {
					t.Fatalf("restore: %v (report %+v)", err, report)
				}
				if report.Inbounds != 3 || report.Clients != 6 {
					t.Fatalf("report counts %d inbounds, %d clients; want 3 and 6", report.Inbounds, report.Clients)
				}
				assertVPNPanelState(t, readVPNPanelState(t), want)
			})
		}
	}
}

// The overview's and the Telegram bot's database-only backup, restored through
// Import, must carry the same native VPN inbounds and users.
func TestDatabaseBackupRestoresOpenVPNAndWireGuard(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the core executable fixture requires a POSIX environment")
	}
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			openScratchPanel := func() {
				if kind == "sqlite" {
					openBackupTestPanel(t, kind)
					return
				}
				base := strings.TrimSpace(os.Getenv("XUI_TEST_PG_DSN"))
				if base == "" {
					t.Skip("set XUI_TEST_PG_DSN to run backups of a PostgreSQL panel")
				}
				_ = database.CloseDB()
				t.Setenv("XUI_DB_FOLDER", t.TempDir())
				t.Setenv("XUI_DB_TYPE", "postgres")
				t.Setenv("XUI_DB_DSN", scratchPostgresDatabase(t, base, "dbbackup"))
				if err := database.InitDB(""); err != nil {
					t.Fatal(err)
				}
			}
			openScratchPanel()
			seedVPNPanel(t)
			want := readVPNPanelState(t)
			data, err := (&ServerService{}).GetDb()
			if err != nil {
				t.Fatal(err)
			}
			openScratchPanel()
			sqliteImportTestCore(t)
			upload, err := os.CreateTemp(t.TempDir(), "backup")
			if err != nil {
				t.Fatal(err)
			}
			defer upload.Close()
			if _, err := upload.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := (&ServerService{}).ImportDB(upload, true); err != nil {
				t.Fatalf("import: %v", err)
			}
			assertVPNPanelState(t, readVPNPanelState(t), want)
		})
	}
}

// A master whose OpenVPN, WireGuard and L2TP inbounds run on its nodes needs
// none of their programs, ports or addresses: the check blocked such a restore.
func TestRestoreLeavesNodeInboundsToTheirNodes(t *testing.T) {
	openBackupTestPanel(t, "sqlite")
	db := database.GetDB()
	node := model.Node{Name: "de", Address: "192.0.2.50", Port: 2053, ApiToken: "token", Enable: true}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	held, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	busy := held.LocalAddr().(*net.UDPAddr).Port
	seedInboundConflictNode(t, "de-ovpn", "192.0.2.50", busy, model.OpenVPN, "", openvpnSettings(t, `{"clients":[{"email":"a","password":"pw-aaaaaaaa","enable":true}]}`), &node.Id)
	seedInboundConflictNode(t, "de-wg", "192.0.2.50", busy, model.WireGuard, "", wgServerSettings(), &node.Id)
	seedInboundConflictNode(t, "de-l2tp", "", l2tp.Port, model.L2TP, "", l2tpSettings(t, `{}`), &node.Id)
	archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
	if err != nil {
		t.Fatal(err)
	}
	prev := commandExists
	commandExists = func(string) bool { return false }
	t.Cleanup(func() { commandExists = prev })

	openBackupTestPanel(t, "sqlite")
	report, err := (&ServerService{cachedIPv4: newServerIP}).InspectBackup(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Issues) != 0 {
		t.Fatalf("issues = %+v, want none for inbounds this server does not run", report.Issues)
	}
	if _, err := (&ServerService{cachedIPv4: newServerIP}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true, Offline: true}); err != nil {
		t.Fatal(err)
	}
	if got := loadInboundByTag(t, "de-ovpn").Listen; got != "192.0.2.50" {
		t.Fatalf("the node's OpenVPN inbound now listens on %q, want the node's own 192.0.2.50", got)
	}
}

// OpenVPN listens on UDP unless set to TCP; the check probed TCP and passed a
// UDP port another program held.
func TestRestoreCheckProbesOpenVPNOnItsOwnTransport(t *testing.T) {
	openBackupTestPanel(t, "sqlite")
	held, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	busy := held.LocalAddr().(*net.UDPAddr).Port
	seedInboundConflict(t, "ovpn-udp", "", busy, model.OpenVPN, "", openvpnSettings(t, `{"server":{"proto":"udp"},"clients":[]}`))
	archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
	if err != nil {
		t.Fatal(err)
	}
	openBackupTestPanel(t, "sqlite")
	report, err := (&ServerService{cachedIPv4: oldServerIP}).InspectBackup(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range report.Issues {
		if i.Code == "portBusy" && i.Params["port"] == strconv.Itoa(busy) {
			return
		}
	}
	t.Fatalf("issues = %+v, want UDP port %d named busy", report.Issues, busy)
}

// manifold backup restore runs with the panel stopped: a core it started
// outlived the command and held every port the panel's own core then needed.
func TestOfflineRestoreStartsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the core executable fixture requires a POSIX environment")
	}
	openBackupTestPanel(t, "sqlite")
	seedVPNPanel(t)
	archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
	if err != nil {
		t.Fatal(err)
	}
	openBackupTestPanel(t, "sqlite")
	sqliteImportTestCore(t)
	if _, err := (&ServerService{cachedIPv4: oldServerIP}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true, Offline: true}); err != nil {
		t.Fatal(err)
	}
	if process := currentXrayProcess(); process != nil && process.IsRunning() {
		t.Fatal("the offline restore left a core running")
	}
}

// A restore whose import fails leaves the server as it was: the certificate it
// had already written over stayed, beside a database that never came.
func TestRestoreUndoesItsFilesWhenTheImportFails(t *testing.T) {
	openBackupTestPanel(t, "sqlite")
	dir := filepath.Join(config.GetDBFolderPath(), "certs")
	kept, added := filepath.Join(dir, "kept.pem"), filepath.Join(dir, "new", "added.pem")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	thisServer := pemOf("CERTIFICATE", "this server")
	if err := os.WriteFile(kept, []byte(thisServer), 0o600); err != nil {
		t.Fatal(err)
	}
	notAPanel := filepath.Join(t.TempDir(), "x.db")
	scratch, err := gorm.Open(sqlite.Open(notAPanel), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := scratch.Exec("CREATE TABLE inbounds (id integer primary key, port integer, stream_settings text)").Error; err != nil {
		t.Fatal(err)
	}
	names := `{"certificates":[{"certificateFile":"` + kept + `","keyFile":"` + added + `"}]}`
	if err := scratch.Exec("INSERT INTO inbounds (port, stream_settings) VALUES (1, ?)", names).Error; err != nil {
		t.Fatal(err)
	}
	if pool, err := scratch.DB(); err == nil {
		_ = pool.Close()
	}
	dbBytes, err := os.ReadFile(notAPanel)
	if err != nil {
		t.Fatal(err)
	}
	files := []BackupFile{{Path: kept, Mode: 0o600}, {Path: added, Mode: 0o600}}
	entries := map[string]string{"database.db": string(dbBytes)}
	for i, body := range []string{pemOf("CERTIFICATE", "backup"), pemOf("PRIVATE KEY", "added")} {
		sum := sha256.Sum256([]byte(body))
		files[i].SHA256 = hex.EncodeToString(sum[:])
		entries["files"+files[i].Path] = body
	}
	manifest, _ := json.Marshal(BackupManifest{Format: backupFormat, Version: backupVersion, Files: files})
	entries["manifest.json"] = string(manifest)

	_, err = (&ServerService{}).RestoreBackup(bytes.NewReader(tarGz(t, entries)), RestoreOptions{KeepPanelAccess: true, Offline: true})
	if err == nil || !strings.Contains(err.Error(), "not a panel database") {
		t.Fatalf("restore error = %v, want the import's refusal", err)
	}
	if got, _ := os.ReadFile(kept); string(got) != thisServer {
		t.Fatalf("%s holds %q after a failed restore, want this server's file back", kept, got)
	}
	if _, err := os.Stat(kept + ".before-restore"); !os.IsNotExist(err) {
		t.Fatalf("the failed restore left %s.before-restore behind", kept)
	}
	if _, err := os.Stat(added); !os.IsNotExist(err) {
		t.Fatalf("the failed restore left %s behind", added)
	}
}

// When the core cannot start after the import, the backup's database is in all
// the same: it must already be fitted to this server, and the report must say so.
func TestRestoreFitsTheDataToThisServerBeforeAnythingStarts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the core executable fixture requires a POSIX environment")
	}
	openBackupTestPanel(t, "sqlite")
	seedInboundConflict(t, "ovpn-bound", "192.0.2.77", 47120, model.OpenVPN, "", openvpnSettings(t, `{"clients":[]}`))
	archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
	if err != nil {
		t.Fatal(err)
	}
	openBackupTestPanel(t, "sqlite")
	sqliteImportTestCore(t)
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	report, err := (&ServerService{cachedIPv4: newServerIP}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true})
	if err == nil || !strings.Contains(err.Error(), "failed to start Xray") {
		t.Fatalf("restore error = %v, want the core's failure to start", err)
	}
	if report == nil || !report.Restored {
		t.Fatalf("report = %+v, want it to say the backup's database is in", report)
	}
	if got := loadInboundByTag(t, "ovpn-bound").Listen; got != "" {
		t.Fatalf("the restored OpenVPN inbound still listens on the old server's %q", got)
	}
}

func useNodeTokenCodec(t *testing.T, mode nodetoken.Mode, ring *nodetoken.Keyring) {
	t.Helper()
	codec, err := nodetoken.NewCodec(mode, ring)
	if err != nil {
		t.Fatal(err)
	}
	nodetoken.Init(codec)
	t.Cleanup(func() {
		off, _ := nodetoken.NewCodec(nodetoken.ModeOff, nil)
		nodetoken.Init(off)
	})
}

// With node-token encryption on, the nodes' tokens are stored sealed with a key
// that lives outside the database: a restore without it could reach no node.
func TestFullBackupCarriesTheNodeTokenKey(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	for _, source := range []string{"key file", "environment"} {
		t.Run(source, func(t *testing.T) {
			openBackupTestPanel(t, "sqlite")
			t.Setenv("NODE_TOKEN_ENCRYPTION", "migration")
			keyFile := filepath.Join(t.TempDir(), "node_token_key.json")
			t.Setenv("XUI_NODE_TOKEN_KEY_FILE", keyFile)
			var ring *nodetoken.Keyring
			var err error
			if source == "key file" {
				if err := os.WriteFile(keyFile, []byte(`{"active":"k1","keys":{"k1":"`+key+`"}}`), 0o600); err != nil {
					t.Fatal(err)
				}
				ring, err = nodetoken.FileKeySource{Path: keyFile}.Load()
			} else {
				t.Setenv("XUI_NODE_TOKEN_KEY", key)
				ring, err = nodetoken.EnvKeySource{Var: "XUI_NODE_TOKEN_KEY"}.Load()
			}
			if err != nil {
				t.Fatal(err)
			}
			useNodeTokenCodec(t, nodetoken.ModeMigration, ring)
			node := model.Node{Name: "de", Address: "192.0.2.50", Port: 2053, ApiToken: "x", Enable: true}
			if err := database.GetDB().Create(&node).Error; err != nil {
				t.Fatal(err)
			}
			sealed, err := nodetoken.Encrypt(node.Id, "node-secret-token")
			if err != nil || !nodetoken.IsEncrypted(sealed) {
				t.Fatalf("sealing the token: %q, %v", sealed, err)
			}
			if err := database.GetDB().Model(&node).Update("api_token", sealed).Error; err != nil {
				t.Fatal(err)
			}
			archive, _, err := (&ServerService{cachedIPv4: oldServerIP}).FullBackup()
			if err != nil {
				t.Fatal(err)
			}

			openBackupTestPanel(t, "sqlite")
			t.Setenv("NODE_TOKEN_ENCRYPTION", "")
			t.Setenv("XUI_NODE_TOKEN_KEY", "")
			targetKey := filepath.Join(t.TempDir(), "keys", "node_token_key.json")
			t.Setenv("XUI_NODE_TOKEN_KEY_FILE", targetKey)
			envFile := filepath.Join(t.TempDir(), "manifold")
			if err := os.WriteFile(envFile, []byte("MANIFOLD_DB_TYPE=sqlite\nNODE_TOKEN_ENCRYPTION=off\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			prevEnv := serviceEnvFile
			serviceEnvFile = func() string { return envFile }
			t.Cleanup(func() { serviceEnvFile = prevEnv })
			useNodeTokenCodec(t, nodetoken.ModeOff, nil)

			if _, err := (&ServerService{}).RestoreBackup(bytes.NewReader(archive), RestoreOptions{KeepPanelAccess: true, Offline: true}); err != nil {
				t.Fatal(err)
			}
			var restored model.Node
			if err := database.GetDB().First(&restored, node.Id).Error; err != nil {
				t.Fatal(err)
			}
			if token, err := nodetoken.Decrypt(restored.Id, restored.ApiToken); err != nil || token != "node-secret-token" {
				t.Fatalf("the restored node's token reads as %q, %v; want the node's own token", token, err)
			}
			if info, err := os.Stat(targetKey); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("key file at %s: %v, %v; want it written with mode 0600", targetKey, info, err)
			}
			env, _ := os.ReadFile(envFile)
			if string(env) != "MANIFOLD_DB_TYPE=sqlite\nNODE_TOKEN_ENCRYPTION=migration\n" {
				t.Fatalf("service environment = %q, want encryption switched on and the rest kept", env)
			}
		})
	}
}
