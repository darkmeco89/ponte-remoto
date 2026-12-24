package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/pion/webrtc/v4"
)

type Config struct {
	ID       string             `json:"id"`
	Secret   string             `json:"secret"` // password protetta da DPAPI
	Enabled  bool               `json:"enabled"`
	Awake    bool               `json:"awake"`
	Confirm  bool               `json:"confirm"`
	Devices  int                `json:"dispositivi"`       // quanti possono collegarsi insieme
	UPnP     bool               `json:"upnp"`              // apre da solo la porta sul router per il collegamento diretto
	Warm     bool               `json:"rapido"`            // tunnel di riserva sempre pronto
	Brokers  []string           `json:"brokers,omitempty"` // facoltativo: server di segnalazione propri
	ICE      []webrtc.ICEServer `json:"ice,omitempty"`     // facoltativo: STUN/TURN propri
	Password string             `json:"-"`
}

func cfgPath(dir string) string { return filepath.Join(dir, "config.json") }

func loadConfig(dir string, system bool) (Config, error) {
	c := Config{Enabled: true, Awake: true, Warm: true, UPnP: true, Devices: 5}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return c, err
	}
	b, err := os.ReadFile(cfgPath(dir))
	if err == nil {
		if json.Unmarshal(b, &c) == nil && c.Secret != "" {
			if raw, e := base64.StdEncoding.DecodeString(c.Secret); e == nil {
				if p, e := unprotect(raw); e == nil {
					c.Password = string(p)
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if len(c.ID) == 9 && len(c.Password) == pwLen {
		return c, nil
	}
	if len(c.ID) != 9 {
		c.ID = newID()
	}
	c.Password = newPassword()
	return c, saveConfig(dir, c, system)
}

func saveConfig(dir string, c Config, system bool) error {
	raw, err := protect([]byte(c.Password), system)
	if err != nil {
		return err
	}
	c.Secret = base64.StdEncoding.EncodeToString(raw)
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := cfgPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, cfgPath(dir))
}
