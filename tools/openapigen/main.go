package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	root := flag.String("root", ".", "repository root containing internal/database/model and internal/web/entity")
	outDir := flag.String("out", "frontend/src/generated", "output directory relative to root")
	flag.Parse()

	if err := run(*root, *outDir); err != nil {
		fmt.Fprintln(os.Stderr, "openapigen:", err)
		os.Exit(1)
	}
}

func run(root, outDir string) error {
	requests := []packageRequest{
		{
			Path: resolveRel(root, "internal/database/model"),
			StructAllow: setOf(
				"User",
				"Inbound",
				"IngressListener",
				"IngressRoute",
				"BackupTarget",
				"Webhook",
				"WebhookDelivery",
				"Certificate",
				"TunnelRelay",
				"TunnelGroup",
				"TunnelBench",
				"Addon",
				"FallbackParentInfo",
				"OutboundTraffics",
				"InboundClientIps",
				"ApiToken",
				"HistoryOfSeeders",
				"Setting",
				"Node",
				"ClientReverse",
				"Client",
				"ClientRecord",
				"ClientInbound",
				"InboundFallback",
				"Host",
				"SubBalancer",
				"AppLocation",
				"AppNotice",
				"SubGuideMedia",
				"AppReport",
				"Role",
				"Plan",
				"AuditEntry",
			),
			AliasAllow: setOf("Protocol"),
			Overrides: map[string][]walkOverride{
				"Inbound": {
					{Field: "Settings", Kind: KindAny},
					{Field: "StreamSettings", Kind: KindAny},
					{Field: "Sniffing", Kind: KindAny},
				},
				"Client": {
					{Field: "KeepAlive", Type: TypeRef{Kind: KindUnion, Variants: []TypeRef{{Kind: KindInt}, {Kind: KindString}}}},
				},
				"ClientRecord": {
					{Field: "KeepAlive", Type: TypeRef{Kind: KindUnion, Variants: []TypeRef{{Kind: KindInt}, {Kind: KindString}}}},
					{Field: "Reverse", Kind: KindAny},
				},
				"InboundClientIps": {
					{Field: "Ips", Kind: KindAny},
				},
				"Host": {
					{Field: "MuxParams", Kind: KindAny},
					{Field: "SockoptParams", Kind: KindAny},
				},
			},
		},
		{
			Path: resolveRel(root, "internal/web/entity"),
			StructAllow: setOf(
				"Msg",
				"AllSetting",
				"AllSettingView",
				"HostGroup",
			),
		},
		{
			Path: resolveRel(root, "internal/xray"),
			StructAllow: setOf(
				"ClientTraffic",
				"Traffic",
			),
		},
		{
			Path: resolveRel(root, "internal/livespeed"),
			StructAllow: setOf(
				"Speed",
				"InboundSpeed",
				"UserSpeed",
				"LiveReport",
			),
		},
		{
			Path: resolveRel(root, "internal/web/live"),
			StructAllow: setOf(
				"InboundFrame",
				"LiveFrame",
			),
			AliasAllow: setOf(),
		},
		{
			Path:        resolveRel(root, "internal/web/websocket"),
			StructAllow: setOf("LiveWatch"),
			AliasAllow:  setOf(),
		},
		{
			Path: resolveRel(root, "internal/xray/geodata"),
			StructAllow: setOf(
				"GeoFile",
				"GeoCategory",
				"GeoEntry",
				"GeoCategoryPage",
				"GeoEntryPage",
			),
			AliasAllow: setOf("GeoKind"),
		},
		{
			Path: resolveRel(root, "internal/web/service"),
			StructAllow: setOf(
				"InboundOption",
				"InboundDeployResult",
				"AppConnStat",
				"GuideSection",
				"HappLinkResult",
				"SubEntry",
				"ClientSlim",
				"ClientRenewalPreviewRequest",
				"ClientRenewalPreview",
				"ClientAccountsRequest",
				"ClientAccount",
				"ClientAccountsResult",
				"ClientPageResponse",
				"ClientsSummary",
				"InboundTrafficSummary",
				"LogEntry",
				"NewUUIDResponse",
				"MLDSA65Response",
				"MLKEM768Response",
				"NodeMutationRequest",
				"NodeView",
				"ProbeResultUI",
				"RealityScanResult",
				"GeodataTokenIssue",
				"AmneziaWGLogs",
				"PeerActivity",
				"HwidSlotStatus",
				"EngineStatus",
				"EngineFailure",
				"WireGuardImportable",
				"WireGuardImportSources",
				"WireGuardImportResult",
				"OpenVPNKeySet",
				"OpenVPNCertInfo",
				"OpenVPNRefusedLine",
				"TunnelView",
				"TunnelRequest",
				"TunnelGroupView",
				"TunnelGroupRequest",
				"TunnelPairing",
				"TunnelSuggestion",
				"TunnelCheckRequest",
				"TunnelCheck",
				"TunnelPortConflict",
				"TunnelPort",
				"TunnelGroupLive",
				"TunnelGroupDrain",
				"TunnelEngines",
				"TunnelUpgrade",
				"TunnelUpgradeResult",
				"TunnelInboundPorts",
				"TunnelHistory",
				"TunnelHistorySample",
				"TunnelStateChange",
				"TunnelBenchReport",
				"TunnelBenchPick",
				"TunnelBenchLink",
				"TunnelBenchLinkRequest",
				"TunnelBenchStartRequest",
				"TunnelBenchProfile",
				"TunnelBenchState",
				"TunnelBenchNote",
				"TunnelBenchGrant",
				"TunnelBenchCreateRequest",
				"TunnelBenchCreated",
				"TunnelBenchEnds",
				"BackupFile",
				"MigrationIssue",
				"MigrationAddress",
				"MigrationTunnel",
				"MigrationReport",
				"AuditPage",
				"AuditSettings",
				"ClientUsageView",
				"UsagePoint",
				"NodeUsage",
				"UserUsage",
				"NodeStatsView",
				"NodeInstallRequest",
				"NodeInstallJob",
				"IngressStatus",
				"BackupTargetView",
				"BackupTargetInput",
				"WebhookView",
				"WebhookInput",
				"WebhookPayload",
				"PanelSummary",
				"UserCounts",
				"CertificateView",
				"CertificateInput",
				"CertificateUpload",
				"ImportPreview",
				"ImportUserPreview",
				"ImportApplyRequest",
				"ImportApplyResult",
				"BulkCreateReport",
				"NodeHealthPoint",
				"AvailabilityBar",
				"ClientLimits",
				"DisconnectRequest",
			),
		},
		{
			Path:        resolveRel(root, "internal/web/service/panel"),
			StructAllow: setOf("ApiTokenView", "PanelUpdateStatus", "AdminView", "AdminInput", "AddonManifest", "AddonView", "AddonInstalled"),
		},
		{
			Path:        resolveRel(root, "internal/web/controller"),
			StructAllow: setOf("TgBotCapabilities", "MeView", "TwoFactorSetupView", "OwnerView", "GuideView", "GuideSectionSave"),
		},
		{
			Path:        resolveRel(root, "internal/amneziawg"),
			StructAllow: setOf("ServerSettings"),
		},
		{
			Path:        resolveRel(root, "internal/amneziawgkern"),
			StructAllow: setOf("Readiness", "Blocker"),
			AliasAllow:  setOf("BlockerCode"),
		},
		{
			Path:        resolveRel(root, "internal/seats"),
			StructAllow: setOf("AccountSeats", "ClientConnection", "ClientRefusal"),
			AliasAllow:  setOf(),
		},
		{
			Path:        resolveRel(root, "internal/tunnel"),
			StructAllow: setOf("TunnelSettings", "SpoofSettings", "HelperStatus", "PortForward", "TunnelStatus", "PathStatus", "PortUse", "PortCheck", "GroupStatus", "GroupMemberStatus", "GroupMemberPath", "GroupMemberTrafficView", "GroupSwitch", "BenchCandidate", "BenchTuning", "BenchMetrics", "BenchHold", "BenchPath", "BenchResult"),
		},
		{
			Path:        resolveRel(root, "internal/backupstore"),
			StructAllow: setOf("File"),
		},
		{
			Path:        resolveRel(root, "internal/sub"),
			StructAllow: setOf("AppProfile", "AppAccount", "AppConfig", "AppPlace", "AppBrowserProxy"),
		},
		{
			Path:        resolveRel(root, "internal/subguide"),
			StructAllow: setOf("GuideBlock"),
		},
		{
			Path:        resolveRel(root, "internal/subtheme"),
			StructAllow: setOf("Theme", "CatalogTheme"),
		},
		{
			Path:        resolveRel(root, "internal/tuic"),
			StructAllow: setOf("TuicServerSettings", "TuicClientSettings"),
		},
	}

	schemas, aliases, err := walkPackages(requests)
	if err != nil {
		return err
	}
	schemas = flattenEmbedded(schemas)

	if len(schemas) == 0 {
		return fmt.Errorf("no schemas produced; nothing to write")
	}

	target := filepath.Join(root, outDir)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}

	zodBuf := &bytes.Buffer{}
	if err := emitZod(zodBuf, schemas, aliases); err != nil {
		return err
	}
	typesBuf := &bytes.Buffer{}
	if err := emitTypes(typesBuf, schemas, aliases); err != nil {
		return err
	}
	examplesBuf := &bytes.Buffer{}
	if err := emitExamples(examplesBuf, schemas, aliases); err != nil {
		return err
	}
	schemasBuf := &bytes.Buffer{}
	if err := emitJSONSchema(schemasBuf, schemas, aliases); err != nil {
		return err
	}

	if err := os.WriteFile(filepath.Join(target, "zod.ts"), zodBuf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(target, "types.ts"), typesBuf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(target, "examples.ts"), examplesBuf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(target, "schemas.ts"), schemasBuf.Bytes(), 0o644); err != nil {
		return err
	}

	fmt.Printf("openapigen: wrote %d schemas to %s\n", len(schemas), target)
	return nil
}

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
