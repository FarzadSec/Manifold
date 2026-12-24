package tunnel

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// portListCase is one case of testdata/port-lists.json, which the form's parser in
// frontend/src/pages/tunnels/portList.ts is held to as well.
type portListCase struct {
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	Transport string        `json:"transport"`
	Engine    int           `json:"engine"`
	Carrier   string        `json:"carrier"`
	PeerIP    string        `json:"peerIp"`
	Text      string        `json:"text"`
	Forwards  []PortForward `json:"forwards"`
	Canonical string        `json:"canonical"`
	Error     string        `json:"error"`
}

func portListCases(t *testing.T) []portListCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/port-lists.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []portListCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestParsePortListReadsWhatTheFormTakes(t *testing.T) {
	for _, tc := range portListCases(t) {
		t.Run(tc.Name, func(t *testing.T) {
			got, err := ParsePortList(tc.Kind, TunnelSettings{Transport: tc.Transport, Engine: tc.Engine, Carrier: tc.Carrier, PeerIP: tc.PeerIP}, tc.Text)
			if tc.Error != "" {
				if err == nil || err.Error() != tc.Error {
					t.Fatalf("error = %v, want %q", err, tc.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.Forwards) {
				t.Fatalf("forwards = %+v, want %+v", got, tc.Forwards)
			}
			if text := FormatPortList(got); text != tc.Canonical {
				t.Fatalf("written back as %q, want %q", text, tc.Canonical)
			}
		})
	}
}

// Rows saved before the list field existed must read as they always did.
func TestStoredForwardRowsStillNormalize(t *testing.T) {
	tun := greClient()
	tun.Settings.Forwards = []PortForward{{Listen: " 443 ", Target: "", Proto: ""}, {Listen: "2201", Target: "22", Proto: "BOTH"}}
	got, err := Normalize(tun)
	if err != nil {
		t.Fatal(err)
	}
	want := []PortForward{{Listen: "443", Proto: ProtoTCP}, {Listen: "2201", Target: "22", Proto: ProtoBoth}}
	if !reflect.DeepEqual(got.Settings.Forwards, want) {
		t.Fatalf("forwards = %+v, want %+v", got.Settings.Forwards, want)
	}
}
