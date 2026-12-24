package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// Tutto deriva da ID + password. Il server di segnalazione vede solo un topic
// casuale e messaggi cifrati: senza la password non si trova nemmeno il PC.

const (
	pbkdfIter  = 600000
	pwAlphabet = "abcdefghjkmnpqrstuvwxyz23456789" // senza i, l, o, 0, 1
	pwLen      = 12
)

type Keys struct {
	Topic string
	Sig   []byte
	Auth  []byte
}

func randIndex(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}

func newID() string {
	b := []byte{byte('1' + randIndex(9))}
	for len(b) < 9 {
		b = append(b, byte('0'+randIndex(10)))
	}
	return string(b)
}

func newPassword() string {
	b := make([]byte, pwLen)
	for i := range b {
		b[i] = pwAlphabet[randIndex(len(pwAlphabet))]
	}
	return string(b)
}

func normCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

func hk(master []byte, label string) []byte {
	out, err := hkdf.Key(sha256.New, master, nil, "ponte-remoto/v1/"+label, 32)
	if err != nil {
		panic(err)
	}
	return out
}

func deriveKeys(id, pw string) Keys {
	m, err := pbkdf2.Key(sha256.New, normCode(pw), []byte("ponte-remoto/v1|"+normCode(id)), pbkdfIter, 32)
	if err != nil {
		panic(err)
	}
	return Keys{Topic: "pr1" + hex.EncodeToString(hk(m, "topic")[:16]), Sig: hk(m, "signal"), Auth: hk(m, "auth")}
}

func gcm(key []byte) cipher.AEAD {
	b, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return a
}

// Messaggi di segnalazione: dir ("h" o "v") lega il messaggio alla direzione.
func sealSignal(key []byte, dir string, msg []byte) string {
	n := make([]byte, 12)
	rand.Read(n)
	return base64.RawURLEncoding.EncodeToString(gcm(key).Seal(n, n, msg, []byte(dir)))
}

func openSignal(key []byte, dir, s string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	if len(b) < 28 {
		return nil, errors.New("messaggio corto")
	}
	return gcm(key).Open(nil, b[:12], b[12:], []byte(dir))
}

func mac(key []byte, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// SecureConn: ECDH effimero autenticato dalla password + AES-256-GCM.
type SecureConn struct {
	rx, tx     cipher.AEAD
	rxN, txN   uint64
	partial    []byte
	maxMessage int
}

const c1Len = 1 + 16 + 65 + 32

func serverHandshake(auth, c1 []byte) (*SecureConn, []byte, error) {
	if len(c1) != c1Len || c1[0] != 1 {
		return nil, nil, errors.New("handshake non valido")
	}
	body, tag := c1[1:82], c1[82:]
	if !hmac.Equal(tag, mac(auth, []byte("C"), body)) {
		return nil, nil, errors.New("password errata")
	}
	peer, err := ecdh.P256().NewPublicKey(body[16:])
	if err != nil {
		return nil, nil, err
	}
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, 16)
	rand.Read(nonce)
	mine := append(nonce, priv.PublicKey().Bytes()...)
	s1 := append([]byte{2}, mine...)
	s1 = append(s1, mac(auth, []byte("S"), body, mine)...)
	secret, err := priv.ECDH(peer)
	if err != nil {
		return nil, nil, err
	}
	th := sha256.Sum256(append(bytes.Clone(c1), s1...))
	okm, err := hkdf.Key(sha256.New, secret, auth, "ponte-remoto/session"+string(th[:]), 64)
	if err != nil {
		return nil, nil, err
	}
	return &SecureConn{rx: gcm(okm[:32]), tx: gcm(okm[32:]), maxMessage: 1 << 20}, s1, nil
}

func ctrNonce(n uint64) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[4:], n)
	return b
}

func (s *SecureConn) seal(final bool, data []byte) []byte {
	p := make([]byte, 1, 1+len(data)+16)
	if final {
		p[0] = 1
	}
	p = append(p, data...)
	out := s.tx.Seal(p[:0], ctrNonce(s.txN), p, nil)
	s.txN++
	return out
}

// open restituisce il messaggio completo quando arriva l'ultimo frammento.
func (s *SecureConn) open(b []byte) ([]byte, bool, error) {
	p, err := s.rx.Open(nil, ctrNonce(s.rxN), b, nil)
	if err != nil {
		return nil, false, err
	}
	s.rxN++
	if len(p) < 1 {
		return nil, false, errors.New("frammento vuoto")
	}
	if len(s.partial)+len(p) > s.maxMessage {
		return nil, false, errors.New("messaggio troppo grande")
	}
	s.partial = append(s.partial, p[1:]...)
	if p[0]&1 == 0 {
		return nil, false, nil
	}
	m := s.partial
	s.partial = nil
	return m, true, nil
}
