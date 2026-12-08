//go:build bedrockintegration

package proxy

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

// laggyNetwork is NetherNet with every packet held back by delay in each direction, so a local BDS
// answers like a Realm 2*delay away.
type laggyNetwork struct {
	minecraft.NetherNet
	delay time.Duration
}

func (n laggyNetwork) wrap(c net.Conn, err error) (net.Conn, error) {
	if err != nil {
		return nil, err
	}
	if _, ok := c.(packet.TransportCapabilities); !ok {
		_ = c.Close()
		return nil, errors.New("laggyNetwork: the NetherNet conn no longer has the packet transport methods this wrapper forwards")
	}
	return newLaggyConn(c, n.delay), nil
}

func (n laggyNetwork) DialContext(ctx context.Context, address string) (net.Conn, error) {
	return n.wrap(n.NetherNet.DialContext(ctx, address))
}

func (n laggyNetwork) DialContextIdentity(ctx context.Context, address, token string, key *ecdsa.PrivateKey) (net.Conn, error) {
	return n.wrap(n.NetherNet.DialContextIdentity(ctx, address, token, key))
}

func (n laggyNetwork) DialContextIdentityProvider(ctx context.Context, address, token string, key *ecdsa.PrivateKey, provider string) (net.Conn, error) {
	return n.wrap(n.NetherNet.DialContextIdentityProvider(ctx, address, token, key, provider))
}

type laggyPacket struct {
	data []byte
	err  error
	due  time.Time
}

// laggyConn delays writes and packet reads by a fixed time, keeping their order.
type laggyConn struct {
	net.Conn
	inner packet.TransportCapabilities
	delay time.Duration
	out   chan laggyPacket
	in    chan laggyPacket
	done  chan struct{}
	once  sync.Once
}

func newLaggyConn(c net.Conn, delay time.Duration) *laggyConn {
	l := &laggyConn{Conn: c, inner: c.(packet.TransportCapabilities), delay: delay,
		out: make(chan laggyPacket, 4096), in: make(chan laggyPacket, 4096), done: make(chan struct{})}
	go func() {
		for {
			select {
			case p := <-l.out:
				time.Sleep(time.Until(p.due))
				if _, err := l.Conn.Write(p.data); err != nil {
					return
				}
			case <-l.done:
				return
			}
		}
	}()
	go func() {
		for {
			data, err := l.inner.ReadPacket()
			select {
			case l.in <- laggyPacket{data: data, err: err, due: time.Now().Add(delay)}:
			case <-l.done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return l
}

func (l *laggyConn) Write(b []byte) (int, error) {
	select {
	case l.out <- laggyPacket{data: append([]byte(nil), b...), due: time.Now().Add(l.delay)}:
		return len(b), nil
	case <-l.done:
		return 0, net.ErrClosed
	}
}

func (l *laggyConn) ReadPacket() ([]byte, error) {
	select {
	case p := <-l.in:
		time.Sleep(time.Until(p.due))
		return p.data, p.err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *laggyConn) Read(b []byte) (int, error) {
	data, err := l.ReadPacket()
	return copy(b, data), err
}

func (l *laggyConn) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Conn.Close()
}

func (l *laggyConn) BatchHeader() []byte     { return l.inner.BatchHeader() }
func (l *laggyConn) DisableEncryption() bool { return l.inner.DisableEncryption() }

func (l *laggyConn) Context() context.Context {
	if c, ok := l.Conn.(interface{ Context() context.Context }); ok {
		return c.Context()
	}
	return context.Background()
}

func (l *laggyConn) Latency() time.Duration {
	if c, ok := l.Conn.(interface{ Latency() time.Duration }); ok {
		return c.Latency() + l.delay
	}
	return l.delay
}

func (l *laggyConn) Abort() error {
	if c, ok := l.Conn.(interface{ Abort() error }); ok {
		l.once.Do(func() { close(l.done) })
		return c.Abort()
	}
	return l.Close()
}

// realmLikeTarget is t treated as a Realm (Realm-safe AutoBuild timing) and reached
// over a link that adds delay each way.
func realmLikeTarget(delay time.Duration, t Target) Target {
	t.IsRealm = true
	t.ID = "realm:latency-test"
	resolve := t.Resolve
	t.Resolve = func(ctx context.Context) (minecraft.Network, string, error) {
		n, addr, err := resolve(ctx)
		nn, ok := n.(minecraft.NetherNet)
		if err != nil || !ok {
			return nil, "", errors.Join(err, errors.New("realmLikeTarget: want a NetherNet target"))
		}
		return laggyNetwork{NetherNet: nn, delay: delay}, addr, nil
	}
	return t
}
