'use strict';
// Collegamento: segnalazione cifrata, WebRTC diretto, tunnel di riserva, canale AES-GCM.
const te = new TextEncoder(), td = new TextDecoder();
const cat = (...a) => { const o = new Uint8Array(a.reduce((n, x) => n + x.length, 0)); let i = 0; for (const x of a) { o.set(x, i); i += x.length } return o };
const sleep = ms => new Promise(r => setTimeout(r, ms));
const rnd = n => crypto.getRandomValues(new Uint8Array(n));
const hex = b => [...b].map(x => x.toString(16).padStart(2, '0')).join('');
const b64 = b => { let s = ''; for (const x of b) s += String.fromCharCode(x); return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '') };
const unb64 = s => Uint8Array.from(atob(s.trim().replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0));
const norm = s => s.toLowerCase().replace(/[^a-z0-9]/g, '');

const BROKERS = ['https://ntfy.sh', 'wss://broker.emqx.io:8084/mqtt', 'wss://broker.hivemq.com:8884/mqtt', 'wss://test.mosquitto.org:8081/mqtt'];
const STUN = [{ urls: 'stun:stun.l.google.com:19302' }, { urls: 'stun:stun.cloudflare.com:3478' }];

const hmacKey = k => crypto.subtle.importKey('raw', k, { name: 'HMAC', hash: 'SHA-256' }, false, ['sign']);
const hmac = async (k, ...p) => new Uint8Array(await crypto.subtle.sign('HMAC', k, cat(...p)));
const aes = k => crypto.subtle.importKey('raw', k, 'AES-GCM', false, ['encrypt', 'decrypt']);
async function hkdf(ikm, salt, info, len) {
  const k = await crypto.subtle.importKey('raw', ikm, 'HKDF', false, ['deriveBits']);
  return new Uint8Array(await crypto.subtle.deriveBits({ name: 'HKDF', hash: 'SHA-256', salt, info }, k, len * 8));
}

const keyCache = new Map();
// raw = {topic, sig, auth} gia' calcolati per un PC salvato: evita quasi un secondo a ogni avvio.
const fromRaw = async raw => { const auth = unb64(raw.auth); return { topic: raw.topic, sig: await aes(unb64(raw.sig)), auth, mac: await hmacKey(auth), raw } };
async function deriveKeys(id, pw, raw) {
  const c = norm(id) + '|' + norm(pw);
  if (keyCache.has(c)) return keyCache.get(c);
  if (raw && raw.topic) { const k = await fromRaw(raw); keyCache.set(c, k); return k }
  const base = await crypto.subtle.importKey('raw', te.encode(norm(pw)), 'PBKDF2', false, ['deriveBits']);
  const m = new Uint8Array(await crypto.subtle.deriveBits({ name: 'PBKDF2', hash: 'SHA-256', iterations: 600000, salt: te.encode('ponte-remoto/v1|' + norm(id)) }, base, 256));
  const d = l => hkdf(m, new Uint8Array(0), te.encode('ponte-remoto/v1/' + l), 32);
  const k = await fromRaw({ topic: 'pr1' + hex((await d('topic')).slice(0, 16)), sig: b64(await d('signal')), auth: b64(await d('auth')) });
  keyCache.set(c, k);
  return k;
}

// ---- MQTT 3.1.1 minimo su WebSocket (QoS 0) ----
class Mqtt {
  constructor(url, topic, onMsg, onUp) {
    this.buf = new Uint8Array(0);
    const ws = this.ws = new WebSocket(url, 'mqtt');
    ws.binaryType = 'arraybuffer';
    const str = s => { const b = te.encode(s); return cat([b.length >> 8, b.length & 255], b) };
    this.str = str;
    ws.onopen = () => this.pkt(0x10, cat(str('MQTT'), [4, 2, 0, 50], str('pv' + hex(rnd(8)))));
    ws.onmessage = e => {
      this.buf = cat(this.buf, new Uint8Array(e.data));
      for (;;) {
        let n = 0, i = 1, m = 1, b;
        do { if (i >= this.buf.length) return; b = this.buf[i++]; n += (b & 127) * m; m *= 128 } while (b & 128);
        if (this.buf.length < i + n) return;
        const t = this.buf[0] >> 4, p = this.buf.slice(i, i + n);
        this.buf = this.buf.slice(i + n);
        if (t === 2 && p[1] === 0) this.pkt(0x82, cat([0, 1], str(topic), [0]));
        else if (t === 9) { this.up = true; onUp(this) }
        else if (t === 3) onMsg(td.decode(p.slice(2 + (p[0] << 8 | p[1]))));
      }
    };
    ws.onclose = ws.onerror = () => { this.up = false };
    this.t = setInterval(() => this.up && this.pkt(0xC0, new Uint8Array(0)), 30000);
  }
  pkt(h, body) {
    const l = []; let n = body.length;
    do { let b = n % 128; n = n >> 7; if (n) b |= 128; l.push(b) } while (n);
    if (this.ws.readyState === 1) this.ws.send(cat([h], l, body));
  }
  pub(topic, m) { this.pkt(0x30, cat(this.str(topic), te.encode(m))) }
  close() { clearInterval(this.t); this.ws.close() }
}

class Ntfy {
  constructor(base, topic, onMsg, onUp) {
    this.base = base;
    const ws = this.ws = new WebSocket(base.replace(/^http/, 'ws') + '/' + topic + '/ws');
    ws.onmessage = e => { let m; try { m = JSON.parse(e.data) } catch { return } if (m.event === 'open') { this.up = true; onUp(this) } else if (m.event === 'message') onMsg(m.message) };
    ws.onclose = ws.onerror = () => { this.up = false };
  }
  pub(topic, m) { fetch(this.base + '/' + topic + '?cache=no&firebase=no', { method: 'POST', body: m }).catch(() => {}) }
  close() { this.ws.close() }
}

class Signal {
  constructor(keys, onMsg, brokers) {
    this.k = keys; this.on = onMsg; this.sent = []; this.seen = new Set();
    const got = async env => {
      try {
        const b = unb64(env);
        const p = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: b.slice(0, 12), additionalData: te.encode('v') }, keys.sig, b.slice(12));
        const s = td.decode(p);
        if (this.seen.has(s)) return;
        this.seen.add(s); this.on(JSON.parse(s));
      } catch { /* messaggio non nostro */ }
    };
    const up = l => { this.any = true; for (const m of this.sent) l.pub(keys.topic + 'h', m) };
    this.links = brokers.map(b => { try { return new (b.startsWith('http') ? Ntfy : Mqtt)(b, keys.topic + 'v', got, up) } catch { return null } }).filter(Boolean);
  }
  async send(o) {
    const iv = rnd(12);
    const c = new Uint8Array(await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: te.encode('h') }, this.k.sig, te.encode(JSON.stringify(o))));
    const m = b64(cat(iv, c));
    this.sent.push(m);
    for (const l of this.links) if (l.up) l.pub(this.k.topic + 'h', m);
  }
  close() { this.links.forEach(l => l.close()) }
}

// ---- trasporti ----
class RtcLink {
  constructor(ice) {
    this.kind = 'diretto';
    this.pc = new RTCPeerConnection({ iceServers: ice });
    this.dc = this.pc.createDataChannel('ponte', { ordered: true });
    this.dc.binaryType = 'arraybuffer';
    this.opened = new Promise(r => this.dc.onopen = r);
    this.dc.onmessage = e => this.onmessage && this.onmessage(new Uint8Array(e.data));
    this.dc.onclose = () => this.end();
    this.pc.onconnectionstatechange = () => { if (['failed', 'closed'].includes(this.pc.connectionState)) this.end() };
  }
  // Parte appena c'e' l'indirizzo pubblico, senza aspettare la fine della ricerca; il resto va a more().
  async offer(more) {
    const all = [], ok = l => !/ tcp /i.test(l);
    let go; const first = new Promise(r => go = r);
    const done = new Promise(r => this.pc.onicecandidate = e => {
      if (!e.candidate || !e.candidate.candidate) { go(); return r() }
      all.push(e.candidate.candidate); if (!/ typ host/.test(e.candidate.candidate)) go();
    });
    await this.pc.setLocalDescription(await this.pc.createOffer());
    await Promise.race([first, sleep(1200)]);
    let host = 0, other = 0;
    const sdp = this.pc.localDescription.sdp.split(/\r?\n/).filter(l => !l.startsWith('a=candidate:') || (ok(l) && (/ typ host/.test(l) ? host++ < 8 : other++ < 6))).join('\n');
    Promise.race([done, sleep(6000)]).then(() => { const late = all.filter(c => ok(c) && !sdp.includes(c.replace(/^candidate:/, ''))).slice(0, 12); if (late.length && !this.over) more(late) });
    return sdp;
  }
  answer(sdp) { return this.pc.setRemoteDescription({ type: 'answer', sdp: sdp.replace(/\r?\n/g, '\r\n') }) }
  async add(l) { for (const candidate of l) await this.pc.addIceCandidate({ candidate, sdpMid: '0', sdpMLineIndex: 0 }).catch(() => {}) }
  send(b) { this.dc.send(b) }
  get buffered() { return this.dc.bufferedAmount }
  end() { if (!this.over) { this.over = true; this.onclose && this.onclose() } }
  close() { this.over = true; this.pc.close() }
}
class WsLink {
  constructor(url) {
    this.kind = 'riserva';
    this.ws = new WebSocket(url); this.ws.binaryType = 'arraybuffer';
    this.opened = new Promise((r, j) => { this.ws.onopen = r; this.ws.onerror = () => j(new Error('ws')) });
    this.ws.onmessage = e => this.onmessage && this.onmessage(new Uint8Array(e.data));
    this.ws.onclose = () => { if (!this.over) { this.over = true; this.onclose && this.onclose() } };
  }
  send(b) { this.ws.send(b) }
  get buffered() { return this.ws.bufferedAmount }
  close() { this.over = true; this.ws.close() }
}

const nonce = n => { const b = new Uint8Array(12); new DataView(b.buffer).setBigUint64(4, BigInt(n)); return b };

// Channel: handshake ECDH autenticato dalla password, poi messaggi cifrati e ordinati.
class Channel {
  static async open(link, keys) {
    const kp = await crypto.subtle.generateKey({ name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);
    const pub = new Uint8Array(await crypto.subtle.exportKey('raw', kp.publicKey));
    const mine = cat(rnd(16), pub);
    const c1 = cat([1], mine, await hmac(keys.mac, te.encode('C'), mine));
    const s1 = await new Promise((r, j) => { link.onmessage = r; link.onclose = () => j(new Error('chiuso')); setTimeout(() => j(new Error('tempo')), 12000); link.send(c1) });
    if (s1.length !== 114 || s1[0] !== 2) throw new Error('handshake');
    const body = s1.slice(1, 82), tag = await hmac(keys.mac, te.encode('S'), mine, body);
    if (tag.some((x, i) => x !== s1[82 + i])) throw new Error('autenticazione');
    const peer = await crypto.subtle.importKey('raw', body.slice(16), { name: 'ECDH', namedCurve: 'P-256' }, false, []);
    const z = new Uint8Array(await crypto.subtle.deriveBits({ name: 'ECDH', public: peer }, kp.privateKey, 256));
    const th = new Uint8Array(await crypto.subtle.digest('SHA-256', cat(c1, s1)));
    const okm = await hkdf(z, keys.auth, cat(te.encode('ponte-remoto/session'), th), 64);
    return new Channel(link, await aes(okm.slice(0, 32)), await aes(okm.slice(32)));
  }
  constructor(link, tx, rx) {
    Object.assign(this, { link, tx, rx, txN: 0, rxN: 0, parts: [], out: Promise.resolve(), inq: Promise.resolve(), bytes: 0 });
    link.onmessage = b => {
      this.bytes += b.length;
      const p = crypto.subtle.decrypt({ name: 'AES-GCM', iv: nonce(this.rxN++) }, this.rx, b);
      this.inq = this.inq.then(async () => {
        const d = new Uint8Array(await p);
        this.parts.push(d.subarray(1));
        if (d[0] & 1) { const m = this.parts.length === 1 ? this.parts[0] : cat(...this.parts); this.parts = []; this.onmessage && this.onmessage(m) }
      }).catch(e => { console.error(e); this.fail() });
    };
    link.onclose = () => this.fail();
  }
  fail() { if (!this.over) { this.over = true; this.link.close(); this.onclose && this.onclose() } }
  send(kind, data) {
    let m = cat([kind.charCodeAt(0)], data);
    do {
      const n = Math.min(m.length, 15000), last = n === m.length;
      const p = crypto.subtle.encrypt({ name: 'AES-GCM', iv: nonce(this.txN++) }, this.tx, cat([last ? 1 : 0], m.subarray(0, n)));
      this.out = this.out.then(async () => { const c = await p; if (!this.over) this.link.send(c) }).catch(() => this.fail());
      m = m.subarray(n);
    } while (m.length);
    return this.out;
  }
  json(o) { return this.send('J', te.encode(JSON.stringify(o))) }
  close() { this.over = true; this.link.close() }
}

// connect prova insieme tutte le strade e usa la prima che si apre:
//   - il tunnel dell'ultima volta (opt.url) e quello comunicato dal PC;
//   - il collegamento diretto, che se arriva secondo subentra comunque con opt.better: ha meno ritardo.
async function connect(id, pw, opt, status) {
  status('Mi collego…');
  const keys = opt.keys || await deriveKeys(id, pw);
  const sid = hex(rnd(12)), urls = new Set(), open = new Set();
  let win = null, over = false, answered = false, rtc = null, rtcDone = !!opt.relay, asked = false;
  let ok, ko; const result = new Promise((a, b) => { ok = a; ko = b });
  const sig = opt.sig && opt.sig.links.some(l => l.ws.readyState < 2) ? opt.sig : new Signal(keys, () => {}, opt.brokers || BROKERS);
  if (opt.sig && opt.sig !== sig) opt.sig.close();
  const end = () => { if (!over) { over = true; sig.close(); for (const l of open) l.close() } };
  const tidy = () => { if (win && rtcDone) end() };
  const drop = l => { open.delete(l); l.close() };
  const won = (ch, l) => {
    open.delete(l);
    if (over) return ch.close();
    if (!win) { win = ch; ok(ch); for (const x of open) if (x !== rtc) drop(x) }
    else if (l === rtc && win.link !== l && opt.better) opt.better(ch);
    else ch.close();
    if (l === rtc) rtcDone = true;
    tidy();
  };
  const viaTunnel = async (url, tries) => {
    if (opt.only || !url || urls.has(url)) return; urls.add(url);
    for (let i = 0; i < tries && !win && !over; i++) {
      const l = new WsLink(url); open.add(l);
      try { if (await Promise.race([l.opened.then(() => true), sleep(8000)])) return won(await Channel.open(l, keys), l) } catch { /* si riprova */ }
      drop(l); await sleep(1000);
    }
  };
  const askTunnel = () => { if (!opt.only && !asked && !win && !over) { asked = true; sig.send({ t: 'relay', sid }) } };
  sig.on = async m => {
    if (m.sid !== sid || over) return;
    answered = true;
    if (m.url) { if (opt.onUrl) opt.onUrl(m.url); viaTunnel(m.url, 8) }
    if (m.t === 'answer') {
      if (!m.url) setTimeout(askTunnel, m.sdp ? 700 : 0);
      if (!m.sdp || !rtc) { rtcDone = true; return tidy() }
      try { await rtc.answer(m.sdp); if (rtc.late) rtc.add(rtc.late); rtc.ready = true } catch { rtcDone = true }
    } else if (m.t === 'cand' && rtc) { if (rtc.ready) rtc.add(m.cands || []); else rtc.late = (rtc.late || []).concat(m.cands || []) }
    else if (m.t === 'relay' && m.err && !win) { if (rtcDone) ko(new Error('riserva')) }
  };
  opt.cancel = () => { end(); ko(new Error('annullato')) };
  viaTunnel(opt.url, 1);
  if (opt.relay) askTunnel();
  else {
    rtc = new RtcLink(opt.ice || STUN); open.add(rtc);
    rtc.opened.then(async () => { try { won(await Channel.open(rtc, keys), rtc) } catch { rtcDone = true; tidy() } });
    rtc.offer(c => sig.send({ t: 'cand', sid, cands: c })).then(sdp => over || sig.send({ t: 'offer', sid, sdp }));
    setTimeout(() => { if (!rtcDone && !over) { rtcDone = true; if (rtc) drop(rtc); if (opt.only && !win) ko(new Error('diretto')); tidy() } }, 25000);
  }
  setTimeout(() => !win && !over && !answered && status('Cerco il PC…'), 2500);
  // Se il PC torna in linea mentre lo si cerca, il messaggio va ripetuto: nessuno lo conserva.
  const again = setInterval(() => { if (win || over || answered) return clearInterval(again); const m = sig.sent[sig.sent.length - 1]; if (m) for (const l of sig.links) if (l.up) l.pub(keys.topic + 'h', m) }, 3500);
  setTimeout(askTunnel, 2500);
  setTimeout(() => !win && !answered && ko(new Error(sig.any ? 'assente' : 'rete')), 20000);
  setTimeout(() => !win && ko(new Error('riserva')), 100000);
  result.catch(end);
  return result;
}
