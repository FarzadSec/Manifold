package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
	"github.com/mhsanaei/3x-ui/v3/internal/wgquick"
)

const hooksTestServerKey = "OEyW2GYBFVHTgB0a4gYZ4pXW0vlwtWRmKEB5H3xPz1Y="

func wireGuardInboundBody(t *testing.T, port int, tag string, settings map[string]any) string {
	t.Helper()
	settings["secretKey"] = hooksTestServerKey
	settings["subnetIp"], settings["subnetCidr"] = fmt.Sprintf("10.%d.%d.0", port/250%250, port%250), 24
	if _, ok := settings["clients"]; !ok {
		settings["clients"] = []any{}
	}
	raw, _ := json.Marshal(settings)
	body, _ := json.Marshal(map[string]any{
		"remark": tag, "tag": tag, "port": port, "protocol": model.WireGuard, "enable": true, "settings": string(raw),
	})
	return string(body)
}

func storedWireGuard(t *testing.T, tag string) (*model.Inbound, wgquick.Hooks) {
	t.Helper()
	var ib model.Inbound
	if err := database.GetDB().Where("tag = ?", tag).First(&ib).Error; err != nil {
		return nil, wgquick.Hooks{}
	}
	inst, ok := wgquick.InstanceFromInbound(&ib)
	if !ok {
		t.Fatalf("stored inbound %s cannot become an interface: %s", tag, ib.Settings)
	}
	return &ib, inst.Hooks
}

func importInboundForm(t *testing.T, f *accessFixture, token, data string) apiReply {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/panel/api/inbounds/import", strings.NewReader(url.Values{"data": {data}}.Encode()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	f.engine.ServeHTTP(rec, req)
	var reply apiReply
	_ = json.Unmarshal(rec.Body.Bytes(), &reply)
	return reply
}

// wg-quick runs an inbound's PreUp/PostUp/PreDown/PostDown as root, so only an account that
// runs the panel may put a command there; an operator's saves keep whatever is stored (P5-01).
func TestOnlyAFullAdminPutsCommandsIntoAWireGuardInterface(t *testing.T) {
	f := newAccessFixture(t)
	op := f.account(t, model.User{Username: "op", Tier: access.TierOperator, MayEditUsers: true})
	opTok := f.token(t, "op", panel.TokenAccess{UserId: op.Id})
	ownerTok := f.token(t, "owner", panel.TokenAccess{UserId: f.owner.Id})
	const ownerHook = "iptables -t nat -A POSTROUTING -o eth0 -j MASQUERADE"
	const planted = "touch /tmp/planted"

	t.Run("an operator cannot create an interface that runs a command", func(t *testing.T) {
		for name, settings := range map[string]map[string]any{
			"postUp":            {"postUp": planted},
			"a key in capitals": {"PostUp": planted},
			"preDown":           {"preDown": planted},
		} {
			tag := "wg-op-" + strings.ReplaceAll(name, " ", "-")
			_, reply := f.call(t, opTok, http.MethodPost, "/inbounds/add", wireGuardInboundBody(t, 47001+len(tag), tag, settings))
			if ib, _ := storedWireGuard(t, tag); reply.Success || ib != nil {
				t.Errorf("%s: an operator stored an interface running a command: %s", name, reply.Msg)
			}
		}
		if reply := importInboundForm(t, f, opTok, wireGuardInboundBody(t, 47010, "wg-op-import", map[string]any{"postUp": planted})); reply.Success {
			t.Errorf("an operator imported an interface running a command")
		}
		if ib, _ := storedWireGuard(t, "wg-op-import"); ib != nil {
			t.Errorf("the imported inbound was stored: %s", ib.Settings)
		}
	})

	t.Run("the owner sets a hook and an operator's edits keep it", func(t *testing.T) {
		if _, reply := f.call(t, ownerTok, http.MethodPost, "/inbounds/add", wireGuardInboundBody(t, 47020, "wg-nat", map[string]any{"postUp": ownerHook})); !reply.Success {
			t.Fatalf("the owner could not set a hook: %s", reply.Msg)
		}
		ib, hooks := storedWireGuard(t, "wg-nat")
		if ib == nil || !slices.Equal(hooks.PostUp, []string{ownerHook}) {
			t.Fatalf("stored hooks = %+v", hooks)
		}
		update := func(settings map[string]any) apiReply {
			_, reply := f.call(t, opTok, http.MethodPost, "/inbounds/update/"+itoa(ib.Id), wireGuardInboundBody(t, 47020, "wg-nat", settings))
			return reply
		}
		for name, settings := range map[string]map[string]any{
			"changed":           {"postUp": planted},
			"added after":       {"postUp": ownerHook + "\n" + planted},
			"another hook":      {"postUp": ownerHook, "preUp": planted},
			"a key in capitals": {"postUp": ownerHook, "POSTUP": planted},
		} {
			if reply := update(settings); reply.Success {
				t.Errorf("%s: an operator changed a hook", name)
			}
			if _, hooks := storedWireGuard(t, "wg-nat"); !slices.Equal(hooks.PostUp, []string{ownerHook}) || len(hooks.PreUp) != 0 {
				t.Fatalf("%s: stored hooks became %+v", name, hooks)
			}
		}
		if reply := update(map[string]any{"postUp": ownerHook, "mtu": 1380}); !reply.Success {
			t.Fatalf("an operator's edit that keeps the hook was refused: %s", reply.Msg)
		}
		if reply := update(map[string]any{"mtu": 1360}); !reply.Success {
			t.Fatalf("an operator's edit without the hooks was refused: %s", reply.Msg)
		}
		stored, hooks := storedWireGuard(t, "wg-nat")
		if !slices.Equal(hooks.PostUp, []string{ownerHook}) || !strings.Contains(stored.Settings, `1360`) {
			t.Fatalf("after the operator's edits: hooks %+v, settings %s", hooks, stored.Settings)
		}
	})
}
