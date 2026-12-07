package launcher

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	bridgeHealthTTL = 5 * time.Second
	bridgeTimeout   = 12 * time.Second
)

var errBridgeInUse = errors.New("A player session is currently active. Disconnect before repairing the MuMu bridge.")

type bridgeOperation struct {
	port   int
	repair bool
	done   chan struct{}
	health BridgeHealth
	err    error
}

// Health shares a recent ADB observation with the launcher and watchdog.
func (m *MuMu) Health(ctx context.Context, port int) BridgeHealth {
	if strings.TrimSpace(m.Serial) == "" {
		return disabledBridgeHealth()
	}
	health, err := m.checkBridge(ctx, port, false, nil)
	if err != nil {
		return BridgeHealth{Status: "unknown", Detail: "MuMu bridge status check did not finish. Try again."}
	}
	return health
}

// PrepareRealm joins any ongoing repair for this port.
func (m *MuMu) PrepareRealm(ctx context.Context, port int) error {
	return m.prepareRealmWhen(ctx, port, nil)
}

func (m *MuMu) prepareRealmWhen(ctx context.Context, port int, allowed func() bool) error {
	if strings.TrimSpace(m.Serial) == "" {
		return errors.New("No MuMu device configured.")
	}
	_, err := m.checkBridge(ctx, port, true, allowed)
	return err
}

func disabledBridgeHealth() BridgeHealth {
	return BridgeHealth{Status: "disabled", Detail: "No MuMu device configured."}
}

func (m *MuMu) checkBridge(ctx context.Context, port int, repair bool, allowed func() bool) (BridgeHealth, error) {
	for {
		if err := ctx.Err(); err != nil {
			return BridgeHealth{}, err
		}
		m.bridgeMu.Lock()
		op := m.bridgeOp
		if op == nil {
			if !repair && m.bridgePort == port && !m.bridgeSnapshot.CheckedAt.IsZero() &&
				time.Since(m.bridgeSnapshot.CheckedAt) < bridgeHealthTTL {
				health := m.bridgeSnapshot
				m.bridgeMu.Unlock()
				return health, nil
			}
			op = &bridgeOperation{port: port, repair: repair, done: make(chan struct{})}
			m.bridgeOp = op
			go m.runBridgeOperation(context.WithoutCancel(ctx), op, allowed)
		}
		m.bridgeMu.Unlock()

		select {
		case <-ctx.Done():
			return BridgeHealth{}, ctx.Err()
		case <-op.done:
			if err := ctx.Err(); err != nil {
				return BridgeHealth{}, err
			}
			if op.port != port {
				continue
			}
			if repair && allowed == nil && errors.Is(op.err, errBridgeInUse) {
				continue
			}
			if repair == op.repair || (!repair && op.err == nil) {
				return op.health, op.err
			}
		}
	}
}

func (m *MuMu) runBridgeOperation(parent context.Context, op *bridgeOperation, allowed func() bool) {
	ctx, cancel := context.WithTimeout(parent, bridgeTimeout)
	defer cancel()
	defer func() {
		m.bridgeMu.Lock()
		if !errors.Is(op.err, errBridgeInUse) {
			m.bridgeSnapshot, m.bridgePort = op.health, op.port
		}
		m.bridgeOp = nil
		close(op.done)
		m.bridgeMu.Unlock()
	}()
	if op.repair {
		if allowed != nil && !allowed() {
			op.err = errBridgeInUse
			return
		}
		op.err = m.repairBridge(ctx, op.port)
		if op.err != nil {
			return
		}
		op.health = readyBridgeHealth(op.port)
	} else {
		op.health = m.probeBridge(ctx, op.port)
	}
	if err := ctx.Err(); err != nil {
		op.health, op.err = BridgeHealth{}, err
		return
	}
	op.health.CheckedAt = time.Now()
}

func readyBridgeHealth(port int) BridgeHealth {
	return BridgeHealth{
		ADBConnected: true,
		TCPReverse:   true,
		UDPRelay:     true,
		Status:       "healthy",
		Detail:       fmt.Sprintf("MuMu bridge ready on loopback port %d (TCP signaling + UDP relay active).", port),
	}
}
