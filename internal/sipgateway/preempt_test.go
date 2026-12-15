package sipgateway

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type trackingHangupBackend struct {
	*mockBackend
	hangupCalls atomic.Int32
}

func (b *trackingHangupBackend) HangupCall(ctx context.Context, deviceID, transport, callID string) error {
	b.hangupCalls.Add(1)
	return b.mockBackend.HangupCall(ctx, deviceID, transport, callID)
}

func TestPreemptRingingCallSkipsBackendHangup(t *testing.T) {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte(i + 1)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)
	voipToken := strings.Repeat("cd", 32)

	pushSent := make(chan struct{}, 1)
	apnsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case pushSent <- struct{}{}:
		default:
		}
		w.Header().Set("apns-id", "apns-preempt-1")
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	backend := &trackingHangupBackend{
		mockBackend: &mockBackend{
			devices: []DeviceBrief{{ID: "ec20", Name: "EC20", Online: true, Transport: "cellular"}},
			alive:   true,
		},
	}
	gw := New(backend, nil)
	gw.yakPusher.client = apnsSrv.Client()
	gw.yakPusher.baseURLOverride = apnsSrv.URL
	gw.ApplyConfig(Config{
		Enabled:       true,
		Mode:          ModeServer,
		ListenAddress: "127.0.0.1",
		Network:       "ipv4",
		Port:          reserveFreeLoopbackPort(t),
		Domain:        "vocat",
		Username:      "1000",
		Password:      "pw123",
		YakPushToken:  voipToken,
		YakPushSecret: secretB64,
		YakPushEnv:    "production",
	})

	gw.HandleIncomingCall(IncomingCall{
		DeviceID:    "ec20",
		DeviceLabel: "EC20",
		Caller:      "13800138000",
		Transport:   "cellular",
	})

	select {
	case <-pushSent:
	case <-time.After(3 * time.Second):
		t.Fatal("expected YakPhone APNs VoIP push to be sent")
	}

	preempted, alreadyActive := gw.PreemptRingingCall("ec20")
	if !preempted || alreadyActive {
		t.Fatalf("expected preempted=true, alreadyActive=false, got preempted=%v alreadyActive=%v", preempted, alreadyActive)
	}

	// 等待 runIncomingBridge 退出清理完毕
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if gw.Status().ActiveCall == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gw.Status().ActiveCall != nil {
		t.Fatalf("expected activeCall to be cleared after preemption, got %+v", gw.Status().ActiveCall)
	}
	if got := backend.hangupCalls.Load(); got != 0 {
		t.Fatalf("expected HangupCall not to be called on preempted call, got %d", got)
	}
}

func TestPreemptRingingCallRespectsActiveCall(t *testing.T) {
	gw := New(&mockBackend{}, nil)
	bc := &bridgeCall{
		gateway: gw,
		info: ActiveCallStatus{
			DeviceID:  "ec20",
			Direction: "inbound",
			State:     "active",
		},
		doneCh: make(chan struct{}),
	}
	gw.callMu.Lock()
	gw.activeCall = bc
	gw.callMu.Unlock()

	preempted, alreadyActive := gw.PreemptRingingCall("ec20")
	if preempted || !alreadyActive {
		t.Fatalf("expected preempted=false, alreadyActive=true, got preempted=%v alreadyActive=%v", preempted, alreadyActive)
	}
	select {
	case <-bc.doneCh:
		t.Fatal("expected active call doneCh not to be closed")
	default:
	}
}
