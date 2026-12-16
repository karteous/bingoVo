package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"vocat/internal/device"
)

type startupFlightSetter struct {
	errors []error
	calls  int
	id     string
}

func (setter *startupFlightSetter) SetFlight(
	_ context.Context,
	id string,
	enabled bool,
) (device.FlightResult, error) {
	setter.calls++
	setter.id = id
	if !enabled {
		return device.FlightResult{}, errors.New("expected flight mode to be enabled")
	}
	if setter.calls <= len(setter.errors) {
		return device.FlightResult{}, setter.errors[setter.calls-1]
	}
	return device.FlightResult{CurrentMode: 4, FlightMode: true, RadioOff: true}, nil
}

func TestProtectVoWiFiStartupRadioRetriesTransientFailure(t *testing.T) {
	transient := errors.New("modem is reopening")
	setter := &startupFlightSetter{errors: []error{transient, transient}}
	if err := protectVoWiFiStartupRadioWithRetry(
		context.Background(), setter, "quectel-1", 3, 0,
	); err != nil {
		t.Fatalf("protect startup radio: %v", err)
	}
	if setter.calls != 3 || setter.id != "quectel-1" {
		t.Fatalf("SetFlight calls = %d, id = %q", setter.calls, setter.id)
	}
}

func TestProtectVoWiFiStartupRadioReturnsLastFailure(t *testing.T) {
	first := errors.New("first")
	last := errors.New("last")
	setter := &startupFlightSetter{errors: []error{first, last}}
	err := protectVoWiFiStartupRadioWithRetry(
		context.Background(), setter, "quectel-1", 2, 0,
	)
	if !errors.Is(err, last) || setter.calls != 2 {
		t.Fatalf("protect startup radio = %v after %d calls", err, setter.calls)
	}
}

func TestParseProcUptime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    time.Duration
		wantOK  bool
	}{
		{name: "cold_boot", content: "12.50 45.67\n", want: 12500 * time.Millisecond, wantOK: true},
		{name: "warm_host", content: "3600.00 7200.00", want: time.Hour, wantOK: true},
		{name: "zero", content: "0 0", want: 0, wantOK: true},
		{name: "empty", content: "", wantOK: false},
		{name: "invalid_text", content: "abc 12.3", wantOK: false},
		{name: "negative", content: "-1.5 0.0", wantOK: false},
		{name: "nan", content: "NaN 0.0", wantOK: false},
		{name: "inf", content: "+Inf 0.0", wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseProcUptime(tc.content)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseProcUptime(%q) = (%v, %v), want (%v, %v)", tc.content, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestStartupModemStabilityWindow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		uptime    time.Duration
		hasUptime bool
		want      time.Duration
	}{
		{name: "cold_boot_under_threshold", uptime: 30 * time.Second, hasUptime: true, want: coldBootModemStableFor},
		{name: "threshold_boundary_is_warm", uptime: coldBootUptimeThreshold, hasUptime: true, want: warmStartModemStableFor},
		{name: "warm_restart", uptime: 10 * time.Minute, hasUptime: true, want: warmStartModemStableFor},
		{name: "no_uptime_defaults_warm", uptime: 0, hasUptime: false, want: warmStartModemStableFor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stableFor, initialWait := startupModemStabilityWindow(tc.uptime, tc.hasUptime)
			if stableFor != tc.want || initialWait != tc.want {
				t.Fatalf("startupModemStabilityWindow(%v, %v) = (%v, %v), want (%v, %v)",
					tc.uptime, tc.hasUptime, stableFor, initialWait, tc.want, tc.want)
			}
		})
	}
}
