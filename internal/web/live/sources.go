package live

import (
	"context"

	"github.com/mhsanaei/3x-ui/v3/internal/amneziawgkern"
	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/l2tp"
	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/mtproto"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/wgquick"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const engineXray = "xray"

// localSources are the engines of this server, Xray first (see Sampler.picture).
func localSources() []*source {
	var (
		xrayService service.XrayService
		core        xray.LiveReader
	)
	inProcess := func(read func() []livespeed.Counter) func(context.Context) ([]livespeed.Counter, error) {
		return func(context.Context) ([]livespeed.Counter, error) { return read(), nil }
	}
	sources := []*source{
		{engine: engineXray, read: func(ctx context.Context) ([]livespeed.Counter, error) {
			port := xrayService.GetXrayAPIPort()
			if port <= 0 || !xrayService.IsXrayRunning() {
				core.Close()
				return nil, nil
			}
			return core.Counters(ctx, port)
		}},
		{engine: string(model.WireGuard), read: inProcess(wgquick.GetManager().LiveCounters)},
		{engine: string(model.OpenVPN), read: inProcess(openvpn.GetManager().LiveCounters)},
		{engine: string(model.L2TP), read: inProcess(l2tp.GetManager().LiveCounters)},
		{engine: string(model.Browser), read: inProcess(browserproxy.GetManager().LiveCounters)},
		{engine: string(model.TUIC), read: inProcess(tuic.GetManager().LiveCounters)},
		{engine: string(model.MTProto), read: inProcess(mtproto.GetManager().LiveCounters)},
		{engine: string(model.AmneziaWG), read: inProcess(amneziaWGCounters)},
	}
	for _, src := range sources {
		src.meter = livespeed.NewMeter()
	}
	return sources
}

// amneziaWGCounters covers kernel interfaces; the embedded ones pass through Xray and count there.
func amneziaWGCounters() []livespeed.Counter {
	manager := amneziawgkern.GetManager()
	if !manager.HasRunning() {
		return nil
	}
	dir, err := loadDirectory()
	if err != nil {
		return nil
	}
	tags := map[int]string{}
	for _, in := range dir.inbounds {
		tags[in.Id] = in.Tag
	}
	return manager.LiveCounters(amneziawgkern.GetCollector(), func(id int) string { return tags[id] })
}
