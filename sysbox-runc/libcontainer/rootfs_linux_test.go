//go:build linux
// +build linux

package libcontainer

import (
	"os"
	"testing"

	"github.com/opencontainers/runc/libcontainer/configs"
)

func TestNeedsSetupDev(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/dev",
				Destination: "/dev",
			},
		},
	}
	if needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be false, got true")
	}
}

func TestNeedsSetupDevStrangeSource(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/devx",
				Destination: "/dev",
			},
		},
	}
	if needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be false, got true")
	}
}

func TestNeedsSetupDevStrangeDest(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/dev",
				Destination: "/devx",
			},
		},
	}
	if !needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be true, got false")
	}
}

func TestNeedsSetupDevStrangeSourceDest(t *testing.T) {
	config := &configs.Config{
		Mounts: []*configs.Mount{
			{
				Device:      "bind",
				Source:      "/devx",
				Destination: "/devx",
			},
		},
	}
	if !needsSetupDev(config) {
		t.Fatal("expected needsSetupDev to be true, got false")
	}
}

func TestMntDestDependsOn(t *testing.T) {
	tests := []struct {
		dest  string
		prior string
		want  bool
	}{
		{"/run", "/run", true},
		{"/run/secrets/kubernetes.io/serviceaccount", "/run", true},
		{"/run/foo", "/run/foo/bar", false},
		{"/runfoo", "/run", false},
		{"/var/run", "/run", false},
		{"/run", "/", true},
		{"/", "/", true},
	}
	for _, tc := range tests {
		if got := mntDestDependsOn(tc.dest, tc.prior); got != tc.want {
			t.Errorf("mntDestDependsOn(%q, %q) = %v, want %v", tc.dest, tc.prior, got, tc.want)
		}
	}
}

func TestGetDefaultRouteFromPath(t *testing.T) {
	// /proc/net/route format (hex, little-endian gateway):
	//
	// Iface   Destination     Gateway         Flags   RefCnt  Use     Metric  Mask            MTU     Window  IRTT
	// eth0    00000000        010011AC        0003    0       0       0       00000000        0       0       0
	// eth0    000011AC        00000000        0001    0       0       0       0000FFFF        0       0       0
	dir := t.TempDir()

	withDefault := dir + "/route_with_default"
	if err := os.WriteFile(withDefault, []byte("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
		"eth0\t000011AC\t0102030A\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n"+
		"eth0\t00000000\t010011AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	gw, err := getDefaultRouteFromPath(withDefault)
	if err != nil {
		t.Fatalf("getDefaultRouteFromPath: unexpected error: %v", err)
	}
	if gw != "172.17.0.1" {
		t.Errorf("getDefaultRouteFromPath = %q, want %q", gw, "172.17.0.1")
	}

	noDefault := dir + "/route_no_default"
	if err := os.WriteFile(noDefault, []byte("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
		"eth0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	gw, err = getDefaultRouteFromPath(noDefault)
	if err != nil {
		t.Fatalf("getDefaultRouteFromPath: unexpected error: %v", err)
	}
	if gw != "" {
		t.Errorf("getDefaultRouteFromPath = %q, want empty string", gw)
	}

	// Short or malformed lines must be skipped, not panic on the field
	// indexing below.
	malformed := dir + "/route_malformed"
	if err := os.WriteFile(malformed, []byte("Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n"+
		"eth0\t00000000\n"+
		"eth0\t00000000\t010011AC\n"+
		"\n"+
		"eth0\t00000000\t010011AC\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	gw, err = getDefaultRouteFromPath(malformed)
	if err != nil {
		t.Fatalf("getDefaultRouteFromPath: unexpected error: %v", err)
	}
	if gw != "172.17.0.1" {
		t.Errorf("getDefaultRouteFromPath = %q, want %q", gw, "172.17.0.1")
	}

	if _, err := getDefaultRouteFromPath(dir + "/nonexistent"); err == nil {
		t.Error("getDefaultRouteFromPath: expected an error for a missing file, got nil")
	}
}
