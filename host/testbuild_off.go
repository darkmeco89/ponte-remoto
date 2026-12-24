//go:build !provatest

package main

import "github.com/pion/webrtc/v4"

const testBuild = false

func testNet(*webrtc.SettingEngine) {}

func testTunnel() string { return "" }

func testNoCaret() bool { return false }
