//go:build provatest

package main

import (
	"net"
	"os"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
)

const testBuild = true

// fakeNet: Wine non elenca le schede di rete, quindi l'indirizzo arriva da fuori.
type fakeNet struct{ stdnet.Net }

func (*fakeNet) Interfaces() ([]*transport.Interface, error) {
	i := transport.NewInterface(net.Interface{Index: 1, MTU: 1500, Name: "prova", Flags: net.FlagUp | net.FlagMulticast})
	i.AddAddress(&net.IPNet{IP: net.ParseIP(os.Getenv("PONTE_TEST_IP")), Mask: net.CIDRMask(24, 32)})
	return []*transport.Interface{i}, nil
}

func testNet(se *webrtc.SettingEngine) {
	if os.Getenv("PONTE_TEST_IP") != "" {
		se.SetNet(&fakeNet{})
	}
}

func testTunnel() string { return os.Getenv("PONTE_TEST_TUNNEL") }

func testNoCaret() bool { return os.Getenv("PONTE_TEST_NOCARET") != "" }
