package proxy

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/df-mc/go-nethernet"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/sandertv/gophertunnel/minecraft"
	"golang.org/x/oauth2"
)

// joinTimeout is how long a joining game may take to connect. On a first join it waits for you to answer
// "Trust this server?", which the library's 20 seconds turned into "Multiplayer Connection Failed".
const joinTimeout = 2 * time.Minute

func joinContext(parent context.Context, _ *nethernet.Conn) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, joinTimeout)
}

// ListenNetherNet uses the same loopback port for HTTP signaling and gameplay
// datagrams, so MuMu can forward each with a separate TCP/UDP bridge.
func ListenNetherNet(addr, keyPath string, target Target, src oauth2.TokenSource, log *slog.Logger) (*Proxy, error) {
	proxy, err := listenNetherNet(addr, keyPath, target, src, log)
	if err != nil {
		closeStatus(target)
	}
	return proxy, err
}

func listenNetherNet(addr, keyPath string, target Target, src oauth2.TokenSource, log *slog.Logger) (*Proxy, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host != "127.0.0.1" {
		return nil, fmt.Errorf("NetherNet must listen on 127.0.0.1")
	}
	issue, err := minecraft.NetherNetServerIdentity(keyPath)
	if err != nil {
		return nil, err
	}
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("listen for NetherNet gameplay: %w", err)
	}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: udp})
	settings := nethernet.NewSettingEngine()
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetICEUDPMux(mux)
	network := minecraft.NetherNet{Log: log, ListenConfig: nethernet.ListenConfig{
		API:                 webrtc.NewAPI(webrtc.WithSettingEngine(settings)),
		IssueServerIdentity: issue,
		ConnContext:         joinContext,
	}}
	p, err := listen(network, udp.LocalAddr().String(), target, src, log)
	if err != nil {
		mux.Close()
		return nil, err
	}
	p.addr = udp.LocalAddr()
	p.ice = mux
	return p, nil
}
