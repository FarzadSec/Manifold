package main

import (
	"fmt"
	"io"
	"net"
	"strings"
	"text/tabwriter"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

const tunnelUsage = `Usage:
  manifold tunnel list           every tunnel end on this server and how it is doing
  manifold tunnel import CODE    add the end a pairing code describes, made on the other panel;
                                 "-" reads the code, which holds the tunnel's secret, from the input

list checks each end itself (its link or BackPack, and three echoes through it), so it
works while the panel's pages are down. An imported end starts within 15 seconds while
the panel runs.
`

// runTunnelCLI lists and imports tunnel ends, for a relay set up over SSH alone.
func runTunnelCLI(args []string, in io.Reader, out io.Writer) int {
	if len(args) == 0 || (args[0] != "list" && args[0] != "import") || (args[0] == "import" && len(args) != 2) {
		_, _ = fmt.Fprint(out, tunnelUsage)
		return 2
	}
	if err := database.InitDB(config.GetDBPath()); err != nil {
		_, _ = fmt.Fprintln(out, "open database:", err)
		return 1
	}
	s := &service.TunnelService{}
	if args[0] == "import" {
		code := args[1]
		if code == "-" {
			raw, err := io.ReadAll(io.LimitReader(in, 1<<16))
			if err != nil {
				_, _ = fmt.Fprintln(out, "reading the code:", err)
				return 1
			}
			code = string(raw)
		}
		v, err := s.Import(strings.TrimSpace(code))
		if err != nil {
			_, _ = fmt.Fprintln(out, "The code was not taken:", strings.TrimSpace(err.Error()))
			return 1
		}
		_, _ = fmt.Fprintf(out, "Added %q (%s, the %s end). It starts within 15 seconds while the panel runs.\n", v.Name, kindName(tunnel.Tunnel{Kind: v.Kind, Settings: v.Settings}), v.Role)
		return 0
	}
	views, err := s.CheckAll(3)
	if err != nil {
		_, _ = fmt.Fprintln(out, err)
		return 1
	}
	if len(views) == 0 {
		_, _ = fmt.Fprintln(out, "No tunnels yet. Import a pairing code, or let your Manifold panel manage this relay.")
		return 0
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tNAME\tKIND\tROLE\tSTATE\tLATENCY\tLOSS\tIN/OUT\tFORWARDS\tNOTE")
	for _, v := range views {
		st := v.Status
		latency, loss := "-", "-"
		if st.LatencyMs > 0 {
			latency = fmt.Sprintf("%.0fms", st.LatencyMs)
		}
		end := tunnel.Tunnel{Kind: v.Kind, Settings: v.Settings}
		if end.HasInterface() {
			loss = fmt.Sprintf("%.0f%%", st.Loss)
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s/%s\t%s\t%s\n", v.Id, v.Name, kindName(end), v.Role, st.State,
			latency, loss, common.FormatTraffic(int64(st.RxBytes)), common.FormatTraffic(int64(st.TxBytes)), forwardsText(v.Settings), st.Error)
	}
	_ = w.Flush()
	return 0
}

// kindName is what carries a tunnel and, for BackPack, the release both ends run.
func kindName(t tunnel.Tunnel) string {
	switch {
	case t.OnV1():
		return "BackPack-1.8:" + t.Protocol()
	case t.OnV2():
		return "BackPack-2.1:" + t.Protocol()
	}
	return strings.ToUpper(t.Kind)
}

// forwardsText lists the relay's ports, then after "back" the client end's.
func forwardsText(s tunnel.TunnelSettings) string {
	text := portsText(s.Forwards)
	if len(s.ReverseForwards) > 0 {
		text += "; back " + portsText(s.ReverseForwards)
	}
	return text
}

func portsText(forwards []tunnel.PortForward) string {
	parts := make([]string, 0, len(forwards))
	for _, f := range forwards {
		target := f.Target
		if target == "" {
			target = f.Listen
		}
		text := f.Listen
		switch {
		case f.Proto == tunnel.ProtoESP:
			text = "esp"
		case f.Host != "":
			text += "→" + net.JoinHostPort(f.Host, target)
		case target != f.Listen:
			text += "→" + target
		}
		if f.Off {
			text += " (off)"
		}
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}
