package server

import (
	"context"
	"testing"

	"vocat/internal/device"
	"vocat/internal/modem"
	"vocat/internal/store"
)

func TestCellularCallMonitorSkipsNative410ButPollsSerialModems(t *testing.T) {
	for _, tc := range []struct {
		name         string
		deviceType   string
		hardwareKind string
		wantQueries  int
	}{
		{name: "native410", deviceType: store.DeviceTypeWiFi410, wantQueries: 0},
		{name: "pcsc_reader_type", deviceType: store.DeviceTypeUSBSIMReader, wantQueries: 0},
		{name: "pcsc_candidate_kind", deviceType: store.DeviceTypePCIeEC20EC25, hardwareKind: "pcsc", wantQueries: 0},
		{name: "serial_ec20", deviceType: store.DeviceTypePCIeEC20EC25, wantQueries: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			database, err := store.Open(ctx, ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			if err := database.UpsertDevice(ctx, store.Device{ID: "test-modem", Name: "Test", DeviceType: tc.deviceType}); err != nil {
				t.Fatal(err)
			}
			queries := 0
			controller := fakeDeviceController{
				entry: device.Device{
					ID:         "test-modem",
					Discovered: true,
					Candidate:  modem.Candidate{HardwareKind: tc.hardwareKind},
				},
				atHandler: func(command string) (modem.Response, error) {
					if command != "AT+CLCC" {
						t.Fatalf("unexpected command: %s", command)
					}
					queries++
					return modem.Response{Final: "OK"}, nil
				},
			}
			s := &Server{store: database, devices: controller}
			s.pollCellularCalls(ctx)
			if queries != tc.wantQueries {
				t.Fatalf("CLCC queries = %d, want %d", queries, tc.wantQueries)
			}
		})
	}
}
