package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/huin/goupnp"
	igd "github.com/huin/goupnp/dcps/internetgateway2"
)

// Router apre sul router di casa (UPnP) la porta del collegamento diretto mentre serve.
// Con molte reti mobili il diretto riesce solo cosi'; la porta parla solo con chi ha
// gia' ricevuto, cifrate, le credenziali di quella sessione, e si richiude alla fine.

type igdClient interface {
	AddPortMappingCtx(ctx context.Context, host string, ext uint16, proto string, in uint16, client string, on bool, desc string, lease uint32) error
	DeletePortMappingCtx(ctx context.Context, host string, ext uint16, proto string) error
	GetExternalIPAddressCtx(ctx context.Context) (string, error)
}

type gateway struct {
	c     igdClient
	local net.IP
}

type Router struct {
	mu   sync.Mutex
	gws  []gateway
	seen time.Time
}

// Discover cerca il router; richiede un paio di secondi, quindi si fa in anticipo.
func (r *Router) Discover(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var gws []gateway
	add := func(c igdClient, s *goupnp.ServiceClient) {
		if ip := s.LocalAddr(); ip != nil {
			gws = append(gws, gateway{c, ip})
		}
	}
	if l, _, err := igd.NewWANIPConnection2ClientsCtx(ctx); err == nil {
		for _, c := range l {
			add(c, &c.ServiceClient)
		}
	}
	if len(gws) == 0 {
		if l, _, err := igd.NewWANIPConnection1ClientsCtx(ctx); err == nil {
			for _, c := range l {
				add(c, &c.ServiceClient)
			}
		}
	}
	if len(gws) == 0 {
		if l, _, err := igd.NewWANPPPConnection1ClientsCtx(ctx); err == nil {
			for _, c := range l {
				add(c, &c.ServiceClient)
			}
		}
	}
	r.mu.Lock()
	r.gws, r.seen = gws, time.Now()
	r.mu.Unlock()
	log.Printf("router con UPnP trovati: %d", len(gws))
}

func publicIP(s string) net.IP {
	ip := net.ParseIP(s).To4()
	// Un indirizzo privato o condiviso (100.64/10) significa che l'operatore ha un altro NAT davanti.
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip[0] == 100 && ip[1]&0xc0 == 64) {
		return nil
	}
	return ip
}

// Map apre le porte dei candidati locali (righe "candidate:...") e restituisce i candidati
// pubblici da mandare al telefono, piu' la funzione che le richiude.
func (r *Router) Map(ctx context.Context, cands []string) (out []string, undo func()) {
	r.mu.Lock()
	gws := r.gws
	r.mu.Unlock()
	type open struct {
		c    igdClient
		port uint16
	}
	var opened []open
	undo = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, o := range opened {
			o.c.DeletePortMappingCtx(ctx, "", o.port, "UDP")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, g := range gws {
		for _, c := range cands {
			f := strings.Fields(c)
			if len(f) < 8 || !strings.EqualFold(f[2], "udp") || f[7] != "host" || !g.local.Equal(net.ParseIP(f[4])) {
				continue
			}
			p, err := strconv.ParseUint(f[5], 10, 16)
			if err != nil {
				continue
			}
			ext, err := g.c.GetExternalIPAddressCtx(ctx)
			ip := publicIP(ext)
			if err != nil || ip == nil {
				break
			}
			port := uint16(p)
			// Alcuni router accettano solo aperture senza scadenza: le richiude undo.
			if g.c.AddPortMappingCtx(ctx, "", port, "UDP", port, f[4], true, "Ponte Remoto", 7200) != nil {
				if err := g.c.AddPortMappingCtx(ctx, "", port, "UDP", port, f[4], true, "Ponte Remoto", 0); err != nil {
					log.Print("UPnP: ", err)
					break
				}
			}
			opened = append(opened, open{g.c, port})
			out = append(out, fmt.Sprintf("candidate:9%d 1 udp 1694498815 %s %d typ srflx raddr %s rport %d", port, ip, port, f[4], port))
			break // una porta per router basta
		}
	}
	return out, undo
}
