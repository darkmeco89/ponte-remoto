'use strict';
const $ = id => document.getElementById(id);
const A = window.Android || null;
const store = { get: (k, d) => { try { return JSON.parse(localStorage.getItem(k)) ?? d } catch { return d } }, set: (k, v) => localStorage.setItem(k, JSON.stringify(v)) };
const opt = Object.assign({ q: 'bil', fps: 30, audio: false, mode: 'pad', speed: 1.4, relay: false, natural: true, noh264: false, follow: true, fab: null }, store.get('opt', {}));
if (!(opt.rev >= 2)) { opt.rev = 2; opt.fps = 60 } // 60 catture al secondo: meno attesa fra tasto e immagine
const saveOpt = () => store.set('opt', opt);
const QUAL = { flu: ['Fluido', 1280, 3000], bil: ['Bilanciato', 1920, 7000], nit: ['Nitido', 3840, 16000] };
const APP = '1.4.0';
const DEV = store.get('dev') || (() => { const d = hex(rnd(12)); store.set('dev', d); return d })(); // distingue questo telefono dagli altri
const TEST = store.get('test', {}); // servizi alternativi, usati nelle prove

let toastT;
function toast(t, ms = 2800) { $('toast').textContent = t; $('toast').hidden = false; clearTimeout(toastT); toastT = setTimeout(() => $('toast').hidden = true, ms) }
function ask(text, yes) {
  return new Promise(r => {
    $('askt').textContent = text; $('asky').textContent = yes;
    const d = $('ask'); d.returnValue = '';
    $('asky').onclick = () => d.close('si'); $('askn').onclick = () => d.close('');
    d.onclose = () => r(d.returnValue === 'si'); d.showModal();
  });
}
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e };
const icon = n => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'), u = document.createElementNS('http://www.w3.org/2000/svg', 'use'); u.setAttribute('href', '#i-' + n); s.append(u); return s };

// Rinomina o rimuove un PC salvato.
function editPc(p) {
  const d = $('edit'); $('editn').value = p.name; d.returnValue = '';
  $('edity').onclick = () => { const n = $('editn').value.trim(); if (n) { updatePc(p.id, { name: n }); drawHome(); redot() } d.close() };
  $('editx').onclick = async () => { d.close(); if (await ask(`Rimuovere "${p.name}" da questo telefono?`, 'Rimuovi')) { store.set('pcs', pcs().filter(x => x.id !== p.id)); const w = ready.get(p.id); if (w && w.sig) w.sig.close(); ready.delete(p.id); drawHome(); redot() } };
  d.onclick = e => { if (e.target === d) d.close() };
  d.showModal();
}
const redot = () => { for (const [id, w] of ready) if (w.dot) dot(id, ...w.dot) };

// ---------------------------------------------------------------- schermata iniziale
const pcs = () => store.get('pcs', []);
const fmtId = s => s.replace(/\D/g, '').slice(0, 9).replace(/(\d{3})(?=\d)/g, '$1 ');
const fmtPw = s => norm(s).slice(0, 12).replace(/(.{4})(?=.)/g, '$1-');
function drawHome() {
  const l = pcs();
  $('saved').hidden = !l.length;
  $('formTitle').textContent = l.length ? 'Collega un altro PC' : 'Collega un PC';
  $('list').replaceChildren(...l.map(p => el('li', {},
    el('button', { className: 'pc', onclick: () => startSession(p) }, el('b', { textContent: p.name }), el('small', { id: 'p' + p.id }, el('i'), 'ID ' + fmtId(p.id))),
    el('button', { className: 'del', textContent: 'Modifica', ariaLabel: 'Modifica ' + p.name, onclick: () => editPc(p) }))));
}
// ---- PC pronti: mentre scegli, il telefono e' gia' in linea con loro ----
// Cosi' al tocco non restano da fare chiavi e segnalazione, e si vede quale PC e' acceso.
const ready = new Map();
const updatePc = (id, o) => { const l = pcs(), p = l.find(x => x.id === id); if (p) { Object.assign(p, o); store.set('pcs', l) } };
const dot = (id, c, t) => { for (const e of [$('p' + id), $('q' + id)]) if (e) { e.className = c; e.title = t; e.setAttribute('aria-label', 'ID ' + fmtId(id) + ', ' + t) } };
async function warmUp() {
  const busy = () => S && panel !== 'pcs'; // durante una sessione solo mentre si sceglie un altro PC
  if (busy() || document.hidden) return;
  for (const p of pcs().slice(0, 6)) {
    if (ready.has(p.id) || (S && S.pc.id === p.id)) continue;
    const w = { at: Date.now() }; ready.set(p.id, w);
    try {
      w.keys = await deriveKeys(p.id, p.pw, p.k);
      if (!p.k) updatePc(p.id, { k: w.keys.raw });
      if (ready.get(p.id) !== w || busy()) continue;
      const sid = hex(rnd(12));
      w.sig = new Signal(w.keys, m => { if (m.sid !== sid) return; w.here = true; w.dot = ['si', 'in linea']; dot(p.id, 'si', 'in linea'); if (m.url) { w.url = m.url; updatePc(p.id, { url: m.url }) } }, TEST.brokers || BROKERS);
      w.sig.send({ t: 'hi', sid });
      // La prima versione del PC non risponde al saluto: le si chiede di preparare subito il tunnel.
      setTimeout(() => { if (ready.get(p.id) === w && !w.here && !w.used) w.sig.send({ t: 'relay', sid }) }, 1500);
      setTimeout(() => { if (ready.get(p.id) === w && !w.here) { w.dot = ['no', 'non risponde']; dot(p.id, 'no', 'non risponde') } }, 7000);
    } catch (e) { console.error(e) }
  }
}
function coolDown(keep) { for (const [id, w] of ready) if (id !== keep) { w.sig && w.sig.close(); ready.delete(id) } }
document.addEventListener('visibilitychange', () => { if (S) return; if (document.hidden) coolDown(); else setTimeout(warmUp, 100) });

for (const [i, f] of [['fid', fmtId], ['fpw', fmtPw]]) $(i).addEventListener('input', e => {
  if (e.inputType && e.inputType.startsWith('delete')) return;
  e.target.value = f(e.target.value); e.target.setSelectionRange(99, 99);
});
$('form').onsubmit = e => {
  e.preventDefault();
  const id = norm($('fid').value), pw = norm($('fpw').value);
  $('ferr').textContent = !/^\d{9}$/.test(id) ? "L'ID è di 9 cifre." : pw.length !== 12 ? 'La password è di 12 caratteri.' : '';
  if ($('ferr').textContent) return;
  document.activeElement.blur();
  startSession({ id, pw, name: $('fname').value.trim() || 'PC ' + fmtId(id), auto: !$('fname').value.trim() }, $('fsave').checked);
};

// ---------------------------------------------------------------- sessione
let S = null;
const viewMsg = () => ({ t: 'view', view: { codec: S.h264 && !opt.noh264 ? 'h264' : 'jpeg', maxw: QUAL[opt.q][1], maxh: QUAL[opt.q][1], fps: opt.fps, kbps: QUAL[opt.q][2], audio: opt.audio, mon: S.mon, cursor: true, up: S.up, dev: DEV, device: A ? A.model() : 'Browser' } });
const send = o => S && S.ch && S.ch.json(o);

function waiting(text, stop) {
  $('wait').hidden = !text; $('wait').classList.toggle('stop', !!stop);
  $('wtext').textContent = text || ''; $('wretry').hidden = !stop; $('wcancel').textContent = stop ? 'Esci' : 'Annulla';
}
const WHY = {
  assente: 'PC non trovato. Controlla che sia acceso, collegato a Internet e che ID e password siano giusti.',
  rete: 'Il telefono non riesce a raggiungere Internet.',
  riserva: 'Il PC risponde, ma questa rete blocca il collegamento. Prova da un\'altra rete.',
};

async function h264ok() {
  try { return (await VideoDecoder.isConfigSupported({ codec: 'avc1.42E028', codedWidth: 1920, codedHeight: 1080 })).supported } catch { return false }
}

const lastMon = new Map(); // per ogni PC, il monitor che si stava guardando
async function startSession(pc, save) {
  endSession(true);
  const s = S = { pc, save, mon: lastMon.get(pc.id) ?? 0, mons: [], zoom: 1, px: 0, py: 0, fw: 0, fh: 0, cx: 0, cy: 0, mods: new Set(), dt: new Map(), up: hex(rnd(12)), lm: 0, kind: 1, tries: 0, files: {}, nf: 0 };
  $('home').hidden = true; $('sess').hidden = false; showUi(false);
  A && A.session(true);
  waiting('Mi collego…');
  s.h264 = await h264ok();
  open(s);
}

async function open(s) {
  if (S !== s) return;
  const w = ready.get(s.pc.id); if (w) w.used = true; coolDown(s.pc.id); ready.delete(s.pc.id);
  const saved = pcs().find(p => p.id === s.pc.id) || s.pc;
  const o = s.o = { relay: opt.relay, brokers: TEST.brokers, ice: TEST.ice, sig: w && w.sig, url: (w && w.url) || s.url || saved.url };
  s.t0 = performance.now();
  let ch;
  try {
    o.keys = (w && w.keys) || await deriveKeys(s.pc.id, s.pc.pw, saved.k);
    if (S !== s) { w && w.sig && w.sig.close(); return }
    o.onUrl = u => { s.url = u; updatePc(s.pc.id, { url: u }) };
    // Il collegamento diretto arrivato dopo prende il posto del tunnel, senza interrompere nulla.
    o.better = c => { if (S !== s || !s.ch || s.asked || Object.keys(s.files).length) return c.close(); const old = s.ch; old.onclose = old.onmessage = null; bind(s, c); setTimeout(() => old.close(), 300) };
    ch = await connect(s.pc.id, s.pc.pw, o, t => S === s && !$('wait').hidden && waiting(t));
  } catch (e) {
    if (S !== s || e.message === 'annullato') return;
    const wait = Date.now() < (s.until || 0);
    if (s.live && (s.tries++ < 8 || wait)) { waiting(wait ? 'Il PC si sta riavviando o aggiornando, aspetto che torni…' : 'Collegamento perso, riprovo…'); await sleep(Math.min(6000, 700 * s.tries)); return open(s) }
    return waiting(WHY[e.message] || 'Collegamento non riuscito. Riprova.', true);
  }
  if (S !== s) return ch.close();
  s.until = 0; bind(s, ch);
  for (const t of [30000, 90000, 240000]) setTimeout(() => goDirect(s), t);
}

// Partiti dal tunnel, si riprova ogni tanto la strada diretta: ha meno ritardo.
async function goDirect(s) {
  if (S !== s || !s.ch || s.ch.link.kind === 'diretto' || opt.relay || s.asked || document.hidden || s.trying) return;
  s.trying = true;
  try { const c = await connect(s.pc.id, s.pc.pw, { keys: s.o.keys, brokers: TEST.brokers, ice: TEST.ice, only: true }, () => {}); if (S === s && s.ch) s.o.better(c); else c.close() } catch { /* questa rete non lo permette */ }
  s.trying = false;
}

function bind(s, ch) {
  s.ch = ch; s.key = false; s.last = Date.now(); s.via = ch.link.kind; s.pb = 0;
  ch.onmessage = m => S === s && s.ch === ch && onMessage(s, m);
  ch.onclose = () => {
    if (S !== s || s.ch !== ch) return;
    stopMedia(s); s.ch = null; failFiles(s);
    // Il programma sul PC si e' chiuso: di solito si sta aggiornando o il PC si riavvia. Lo si aspetta.
    if (s.bye === 'Programma chiuso sul PC') { s.bye = null; s.until = Date.now() + 240000; waiting('Il PC si sta riavviando o aggiornando, aspetto che torni…'); return setTimeout(() => open(s), 1200) }
    if (s.bye) return waiting(s.bye, true);
    if (document.hidden) { s.resume = true; return }
    // Se torna subito non copre lo schermo con un avviso.
    setTimeout(() => { if (S === s && !s.ch) waiting('Collegamento perso, riprovo…') }, 900);
    open(s);
  };
  ch.json(viewMsg()); ch.json({ t: 'ping', n: performance.now() }); setTimeout(() => s.ch === ch && ch.json({ t: 'ping', n: performance.now() }), 900);
  clearInterval(s.pt);
  s.pt = setInterval(() => {
    if (!s.ch) return;
    s.ch.json({ t: 'ping', n: performance.now() });
    s.kb = Math.round((s.ch.bytes - (s.pb || 0)) * 8 / 3000); s.pb = s.ch.bytes;
    if (Date.now() - s.last > 25000) s.ch.fail();
    drawStats();
  }, 3000);
}

// Passando da Wi-Fi a dati mobili la vecchia linea muore in silenzio: si controlla subito.
function netChanged() {
  const s = S; if (!s || !s.ch) return;
  const ch = s.ch, t = Date.now(); ch.json({ t: 'ping', n: performance.now() });
  setTimeout(() => { if (S === s && s.ch === ch && s.last < t) ch.fail() }, 2500);
}
addEventListener('online', netChanged);
if (navigator.connection) navigator.connection.addEventListener('change', netChanged);

function stopMedia(s) { if (s.dec && s.dec.state !== 'closed') s.dec.close(); s.dec = null }
function endSession(quiet) {
  const s = S; if (!s) return;
  if (s.live) lastMon.set(s.pc.id, s.mon);
  S = null; clearInterval(s.pt); s.o && s.o.cancel && s.o.cancel();
  if (s.ch) s.ch.close(); stopMedia(s); failFiles(s);
  if (s.ac) s.ac.close();
  $('sess').hidden = true; $('home').hidden = false; closePanel(); showUi(false); $('kin').blur();
  $('toast').hidden = true;
  if (quiet) return; // si passa subito a un altro PC
  A && A.session(false);
  drawHome(); warmUp();
}
$('wcancel').onclick = () => endSession();
$('wretry').onclick = () => { S.tries = 0; S.bye = null; open(S) };
document.addEventListener('visibilitychange', () => { if (S && S.ch && S.live) { send({ t: 'pause', d: document.hidden ? 1 : 0 }); S.last = Date.now() } if (!document.hidden && S && S.resume) { S.resume = false; waiting('Riprendo il collegamento…'); open(S) } });

function onMessage(s, m) {
  s.last = Date.now();
  switch (m[0]) {
    case 67: { const v = new DataView(m.buffer, m.byteOffset); s.kind = m[5]; return remoteCur(s, v.getUint16(1), v.getUint16(3)) }
    case 86: return onVideo(s, m);
    case 83: return onAudio(s, m);
    case 70: return onFileData(s, m);
    case 74: return onJson(s, JSON.parse(td.decode(m.subarray(1))));
  }
}

function onJson(s, j) {
  switch (j.t) {
    case 'confirm': s.asked = true; waiting('Premi "Accetta" sul PC per continuare.'); break;
    case 'welcome':
      s.live = true; s.tries = 0; s.service = j.service; s.host = j.host; s.lc = j.v >= 2; s.pcv = j.ver || (j.v >= 2 ? '1.1.0' : '1.0'); if (!s.t1) s.t1 = Math.round(performance.now() - s.t0); drawCur();
      if (s.save) {
        if (s.pc.auto && j.host) s.pc.name = j.host; delete s.pc.auto; // nome di Windows solo se non se n'e' scelto uno
        s.pc.k = s.o.keys && s.o.keys.raw;
        store.set('pcs', [s.pc, ...pcs().filter(p => p.id !== s.pc.id)]); s.save = false;
        $('form').reset();
      }
      break;
    case 'caret': {
      // Alcuni programmi danno una posizione sempre uguale: vale solo se si muove mentre si scrive.
      const p = s.pcCaret; if (!p || Math.abs(p.x - j.x) + Math.abs(p.y - j.y) > 1e-4) { s.pcCaret = j; s.still = 0; s.caret = { x: j.x, y: j.y, h: j.h }; confirmed(s); if (!s.ownPan) showCaret() }
      break;
    }
    case 'mons': s.mons = j.list || []; if (s.mon >= s.mons.length || s.mon < -1) setMon(0); drawMonLabel(); if (panel === 'mon') openPanel('mon', true); break;
    case 'pong': s.rtt = Math.round(performance.now() - j.n); s.hg = j.g; s.he = j.e; drawStats(); break;
    case 'peers': {
      const l = j.list || [], old = s.peers || [];
      if (s.peers) for (const p of l) if (!p.me && !old.some(o => o.id === p.id)) toast(p.name + ' si è collegato');
      if (s.peers) for (const o of old) if (!o.me && !l.some(p => p.id === o.id)) toast(o.name + ' si è scollegato');
      s.peers = l; if (panel === 'more') openPanel('more', true); break;
    }
    case 'bye': s.bye = j.text; break;
    case 'toast': toast(j.text); break;
    case 'clip': if (A) A.clipSet(j.text); else s.clip = j.text; toast('Testo copiato dal PC'); break;
    case 'clipok': if (s.pasting) { s.pasting = false; tap({ ch: 'v' }, [0x11]) } else toast('Appunti inviati al PC'); break;
    case 'ls': s.ls = j; if (panel === 'files') openPanel('files', true); break;
    default: onFileJson(s, j);
  }
}

// ---------------------------------------------------------------- video
const cv = $('cv'), ctx = cv.getContext('2d', { alpha: false });
const ackNow = (s, q) => { const b = new Uint8Array(4); new DataView(b.buffer).setUint32(0, q); s.ch && s.ch.send('A', b) };

function shown(s, w, h) {
  if (cv.width !== w || cv.height !== h) { cv.width = w; cv.height = h }
  if (s.fw !== w || s.fh !== h) { s.fw = w; s.fh = h; layout() }
  if (!$('wait').hidden && s.ch) { waiting(''); showUi(true) }
  s.nf++;
  if (seen) setTimeout(seekText, 0, s); // dopo il disegno, senza ritardarlo
}

function spsCodec(d) {
  for (let i = 0; i + 7 < d.length; i++) if (d[i] === 0 && d[i + 1] === 0 && d[i + 2] === 1 && (d[i + 3] & 31) === 7) return 'avc1.' + hex(d.subarray(i + 4, i + 7));
  return 'avc1.42E028';
}

function decoder(s, codec, w, h) {
  stopMedia(s);
  s.dec = new VideoDecoder({
    output: f => { if (S === s) { const t = s.dt.get(f.timestamp); if (t) { s.dt.delete(f.timestamp); s.decMs = (s.decMs || 10) * .9 + (performance.now() - t) * .1 } shown(s, f.displayWidth, f.displayHeight); ctx.drawImage(f, 0, 0) } f.close() },
    error: e => {
      console.error(e); s.key = false;
      if ((s.verr = (s.verr || 0) + 1) >= 3) { s.h264 = false; toast('Passo alla modalità compatibile'); send(viewMsg()) } else send({ t: 'kf' });
    },
  });
  s.dec.configure({ codec, codedWidth: w, codedHeight: h, optimizeForLatency: true });
  s.dcfg = codec + w + 'x' + h;
}

async function onVideo(s, m) {
  const v = new DataView(m.buffer, m.byteOffset), key = (m[2] & 1) === 1, q = v.getUint32(3), w = v.getUint16(7), h = v.getUint16(9);
  const cx = v.getUint16(11), cy = v.getUint16(13), d = m.subarray(15);
  s.kind = m[2] >> 1; remoteCur(s, cx, cy);
  if (m[1] === 0) {
    if (key) { const c = spsCodec(d); if (!s.dec || s.dec.state === 'closed' || s.dcfg !== c + w + 'x' + h) decoder(s, c, w, h); s.key = true }
    if (!s.key || !s.dec || s.dec.state !== 'configured') { ackNow(s, q); if (!key) send({ t: 'kf' }); return }
    if (s.dt.size > 40) s.dt.clear(); s.dt.set(q * 1000, performance.now());
    s.dec.decode(new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp: q * 1000, data: d }));
    // La conferma regola il ritmo del PC: se il decoder e' indietro, aspetta.
    for (let i = 0; i < 60 && s.dec && s.dec.decodeQueueSize > 4; i++) await sleep(5);
    ackNow(s, q);
  } else {
    let o = 2; const jobs = [];
    const dv = new DataView(d.buffer, d.byteOffset);
    for (let n = dv.getUint16(0); n--;) {
      const [x, y] = [dv.getUint16(o), dv.getUint16(o + 2)], len = dv.getUint32(o + 8);
      jobs.push(createImageBitmap(new Blob([d.slice(o + 12, o + 12 + len)], { type: 'image/jpeg' })).then(b => [b, x, y]));
      o += 12 + len;
    }
    s.jq = (s.jq || Promise.resolve()).then(async () => {
      const r = await Promise.all(jobs);
      if (S !== s) return;
      shown(s, w, h);
      for (const [b, x, y] of r) { ctx.drawImage(b, x, y); b.close() }
      ackNow(s, q);
    }).catch(() => { ackNow(s, q); send({ t: 'kf' }) });
  }
}

// ---- puntatore ----
// Lo disegna il telefono e si muove subito col dito; quando il dito si ferma vale la posizione del PC.
const CUR = { 1: 'M0 0V15.5L3.8 12.2L6.3 17.6L8.9 16.4L6.4 11.2H11.3Z', 2: 'M-3.5-9h2.7v18h-2.7v1.8H3.5V9H.8V-9H3.5v-1.8H-3.5z', 3: 'M-1.5 9L-6 3.5Q-6.5 1.5-4 2.3L-2.5 4V-7Q-1-9 .5-7V0L6 1.5Q7.5 2 7 4L6 9Z', 4: 'M-10 0L-5-4V-1.3H5V-4L10 0L5 4V1.3H-5V4Z', 8: 'M0-10L3-6H1V-1H6V-3L10 0L6 3V1H1V6H3L0 10L-3 6H-1V1H-6V3L-10 0L-6-3V-1H-1V-6H-3Z', 9: 'M-5-8H5L1 0L5 8H-5L-1 0Z', 10: 'M-1-9H1V-1H9V1H1V9H-1V1H-9V-1H-1Z' };
const TURN = { 5: 90, 6: 45, 7: -45 };
function drawCur() {
  const s = S, e = $('cur'), on = s && s.lc && s.k && s.kind && s.seen; e.style.display = on ? 'block' : 'none'; if (!on) return;
  if (e.k !== s.kind) { e.k = s.kind; $('curp').setAttribute('d', CUR[TURN[s.kind] ? 4 : s.kind] || CUR[1]) }
  e.style.transition = cv.style.transition;
  e.style.transform = `translate(${s.px + s.cx * s.fw * s.k}px,${s.py + s.cy * s.fh * s.k}px) rotate(${TURN[s.kind] || 0}deg)`;
}
function remoteCur(s, cx, cy) {
  if (cx === 65535) { s.seen = performance.now() - s.lm < 600; return drawCur() }
  if (s.lc && performance.now() - s.lm < Math.max(250, (s.rtt || 100) * 1.6)) return drawCur(); // comanda il dito
  const x = cx / 65534, y = cy / 65534, moved = Math.abs(x - s.cx) + Math.abs(y - s.cy) > 1e-4 || !s.seen;
  s.cx = x; s.cy = y; s.seen = true; drawCur(); if (moved) follow();
}
function monSize(s) {
  const l = s.mons; if (!l.length) return [s.fw, s.fh]; if (l[s.mon]) return [l[s.mon].w, l[s.mon].h];
  return [Math.max(...l.map(m => m.x + m.w)) - Math.min(...l.map(m => m.x)), Math.max(...l.map(m => m.y + m.h)) - Math.min(...l.map(m => m.y))];
}
function localCur(x, y) { const s = S; if (!s.lc) return; s.cx = Math.min(1, Math.max(0, x)); s.cy = Math.min(1, Math.max(0, y)); s.lm = performance.now(); s.seen = true; drawCur(); follow() }

// ---- inquadratura ----
let viewH = innerHeight;
// Zona davvero visibile: sopra la tastiera e, se aperta, sopra la riga dei tasti.
function area() { return [innerWidth, viewH - ($('keys').hidden ? 0 : $('keys').offsetHeight)] }
function layout() {
  const s = S; if (!s || !s.fw) return;
  const [W, H] = area(), k = Math.min(W / s.fw, H / s.fh) * s.zoom, w = s.fw * k, h = s.fh * k;
  // Se l'immagine e' piu' piccola resta centrata (in verticale un po' piu' in alto).
  s.px = w <= W ? (W - w) / 2 : Math.min(0, Math.max(W - w, s.px));
  s.py = h <= H ? (H - h) * (H > W ? .32 : .5) : Math.min(0, Math.max(H - h, s.py));
  s.k = k;
  cv.style.transform = `translate(${s.px}px,${s.py}px) scale(${k})`; drawCur();
}
function zoomAt(z, x, y) {
  const s = S; z = Math.min(6, Math.max(1, z));
  const fx = (x - s.px) / s.k, fy = (y - s.py) / s.k, k = s.k * z / s.zoom;
  s.zoom = z; s.px = x - fx * k; s.py = y - fy * k; layout();
}
function follow() {
  const s = S; if (!s || !s.k || typing() || opt.mode !== 'pad' || s.zoom <= 1.01 || (G && G.two)) return;
  const [W, H] = area(), x = s.px + s.cx * s.fw * s.k, y = s.py + s.cy * s.fh * s.k, mx = W * .25, my = H * .25;
  const dx = x < mx ? mx - x : x > W - mx ? W - mx - x : 0, dy = y < my ? my - y : y > H - my ? H - my - y : 0;
  if (dx || dy) { s.px += dx; s.py += dy; layout() }
}

// ---- seguire il testo ----
// Se il PC non dice dove si scrive (o si sbaglia), lo si ricava dall'immagine: dopo un tasto
// cambia la riga del testo. Si confrontano copie a meta' risoluzione, solo mentre si scrive;
// agganciata la riga basta la fascia intorno: costa meno e ignora orologi e animazioni altrove.
const eye = document.createElement('canvas'), ectx = eye.getContext('2d', { willReadFrequently: true });
let seen = null, lineY = 0, ptrY = -1, hooked = false, miss = 0, missKey = 0;
function snapshot(s) {
  const w = s.fw >> 1, H = s.fh >> 1, h = hooked ? Math.min(H, Math.max(90, H >> 2)) : H, y0 = hooked ? Math.round(Math.max(0, Math.min(H - h, lineY - h / 2))) : 0;
  if (eye.width !== w || eye.height !== h) { eye.width = w; eye.height = h }
  ectx.drawImage(cv, 0, y0 * 2, w * 2, h * 2, 0, 0, w, h);
  return { w, h, H, y0, at: performance.now(), d: ectx.getImageData(0, 0, w, h).data };
}
const unhook = () => { hooked = false; miss = 0; seen = null };
function beforeKey(s) {
  const now = performance.now(); s.still = (s.still || 0) + 1; s.keyP = now;
  if (!s.fw || !kbdOpen() || !opt.follow || (s.still < 2 && s.pcv !== '1.0')) return;
  const py = s.cy * (s.fh >> 1); if (Math.abs(py - ptrY) > 2) { ptrY = lineY = py; unhook() } // puntatore spostato: forse si scrive altrove
  if (!seen || now - seen.at > 400) seen = snapshot(s);
}
function seekText(s) {
  const now = performance.now();
  if (S !== s || !seen) return;
  if (now - s.keyP > 1800 || !kbdOpen()) { seen = null; return }
  if (now - seen.at < 45) return;
  const a = seen, b = snapshot(s); seen = b; if (a.w !== b.w || a.h !== b.h || a.y0 !== b.y0) return;
  const { w, h, H, y0 } = b, A = a.d, B = b.d, bands = []; let gap = 99;
  for (let y = 0; y < h; y++) {
    let l = -1, q = -1;
    for (let x = 0, i = y * w * 4 + 1; x < w; x++, i += 4) { const d = A[i] - B[i]; if (d > 44 || d < -44) { if (l < 0) l = x; q = x } }
    if (l < 0) { gap++; continue }
    if (gap > 2) bands.push({ t: y + y0, b: y + y0 + 1, l, r: q }); else { const z = bands[bands.length - 1]; z.b = y + y0 + 1; z.l = Math.min(z.l, l); z.r = Math.max(z.r, q) }
    gap = 0;
  }
  // La riga accanto a dove si scriveva (all'inizio, al puntatore); la prima volta va bene anche la piu' in alto.
  let best = null, near = 0, close = false;
  if (bands.length < 24) for (const z of bands) {
    const t = z.b - z.t; if (t < 3 || t > Math.max(14, H / 14)) continue;
    const d = Math.abs((z.t + z.b) / 2 - lineY), c = d < 3 * Math.max(t, 8); if (!best || (c && (!close || d < near))) { best = z; near = d; close = c }
  }
  if (!best || (hooked && !close)) { if (hooked && missKey !== s.keyP) { missKey = s.keyP; if (++miss > 5) unhook() } return }
  hooked = true; miss = 0; lineY = (best.t + best.b) / 2;
  s.caret = { x: (best.r + 1) / w, y: best.t / H, h: (best.b - best.t) / H };
  confirmed(s); if (!s.ownPan) showCaret();
}

// Misura quanto passa dal tasto alla lettera scritta dal PC (si legge in Opzioni).
let keyT = [];
function confirmed(s) {
  const now = performance.now(), lim = now - Math.max(20, (s.rtt || 0) * .8), old = keyT.filter(t => t < lim);
  if (old.length) { const v = now - old[old.length - 1]; if (v < 3000) s.lag = Math.round(s.lag ? s.lag * .7 + v * .3 : v) }
  keyT = keyT.filter(t => t >= lim);
}

// Finche' si scrive comanda il cursore di testo, non il puntatore del mouse.
const kbdOpen = () => document.activeElement === kin;
const typing = () => S && kbdOpen() && opt.follow && S.keyT && Date.now() - S.keyT < 4000;
let glideT;
function glide() { cv.style.transition = 'transform .14s ease-out'; clearTimeout(glideT); glideT = setTimeout(() => cv.style.transition = '', 180) }
function showCaret() {
  const s = S; if (!s || !s.k || !kbdOpen() || !opt.follow || (G && G.two)) return;
  // Senza notizie del cursore di testo vale il puntatore: di solito e' nel campo appena toccato.
  const c = s.caret || { x: s.cx, y: s.cy, h: .02 }, [W, H] = area();
  if (s.zoom < 1.3 && !s.autoZoom && W < H * 1.6) {
    // Da lontano il testo sarebbe illeggibile: ingrandisce, e a tastiera chiusa torna com'era.
    const z = Math.min(3.2, Math.max(1, .52 / s.k * s.zoom));
    if (z > 1.3) { s.autoZoom = s.zoom; glide(); zoomAt(z, s.px + c.x * s.fw * s.k, s.py + c.y * s.fh * s.k) }
  }
  const x = s.px + c.x * s.fw * s.k, y = s.py + c.y * s.fh * s.k, h = Math.max(14, c.h * s.fh * s.k);
  const l = W * .12, r = W * .82, t = 18, b = H - h - Math.min(70, H * .22);
  const dx = x < l ? l - x : x > r ? W * .55 - x : 0, dy = y < t ? H * .3 - y : y > b ? b - y : 0;
  if (dx || dy) { glide(); s.px += dx; s.py += dy; layout() }
}
function kbdClosed() {
  keyT = []; unhook();
  const s = S; if (!s) return;
  if (s.autoZoom) { glide(); s.zoom = s.autoZoom; s.autoZoom = 0; layout() }
  s.ownPan = false; s.keyT = 0;
}

const vv = window.visualViewport;
let fullH = 0, fullW = 0;
function onSize() {
  const was = viewH; viewH = vv ? vv.height : innerHeight;
  if (innerWidth !== fullW) { fullW = innerWidth; fullH = 0 }
  fullH = Math.max(fullH, viewH);
  // La tastiera chiusa con la freccia di Android non toglie il fuoco: lo facciamo noi.
  if (A && kbdOpen() && viewH > was + 80 && viewH > fullH - 40) kin.blur();
  const low = Math.max(0, innerHeight - viewH) + 'px';
  $('keys').style.bottom = low; $('panel').style.marginBottom = low;
  closeMenu(); placeFab(); layout(); kbdOpen() ? showCaret() : follow();
}
if (vv) vv.addEventListener('resize', onSize); addEventListener('resize', onSize);

// ---------------------------------------------------------------- mouse e tocco
const stage = $('stage'), pts = new Map();
let G = null, lastTap = { t: 0, x: 0, y: 0 }, mrx = 0, mry = 0, mabs = null, raf = 0;
const btn = (b, d) => { flush(); send({ t: 'mb', b, d: d ? 1 : 0 }) };
const click = b => { btn(b, 1); btn(b, 0); nudge() };
const buzz = () => A ? A.buzz() : navigator.vibrate && navigator.vibrate(12);
function flush() {
  raf = 0;
  if (mabs) { send({ t: 'mm', x: mabs[0], y: mabs[1] }); localCur(...mabs); mabs = null }
  const x = Math.trunc(mrx), y = Math.trunc(mry);
  if (x || y) { mrx -= x; mry -= y; send({ t: 'mr', x, y }); const [w, h] = monSize(S); localCur(S.cx + x / w, S.cy + y / h) }
}
const later = () => { raf = raf || requestAnimationFrame(flush) };
function toPC(x, y) { const s = S; return [Math.min(1, Math.max(0, (x - s.px) / (s.fw * s.k))), Math.min(1, Math.max(0, (y - s.py) / (s.fh * s.k)))] }
const absTo = (x, y) => { mabs = toPC(x, y); later() };
let wx = 0, wy = 0;
function wheel(dx, dy) {
  wx += dx; wy += dy;
  const x = Math.trunc(wx / 10) * 10, y = Math.trunc(wy / 10) * 10;
  if (x || y) { wx -= x; wy -= y; send({ t: 'wh', x, y }) }
}

stage.addEventListener('pointerdown', e => {
  if (!S || !S.fw) return;
  e.preventDefault(); closePanel(); closeMenu(); cv.style.transition = '';
  stage.setPointerCapture(e.pointerId);
  if (e.pointerType === 'mouse') { absTo(e.clientX, e.clientY); return btn([0, 2, 1][e.button] ?? 0, 1) }
  pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (pts.size === 1) {
    const now = performance.now();
    G = { t: now, x: e.clientX, y: e.clientY, again: now - lastTap.t < 280 && Math.hypot(e.clientX - lastTap.x, e.clientY - lastTap.y) < 40, n: 1 };
    G.lp = setTimeout(() => {
      if (!G || G.moved || G.two) return;
      G.long = true; buzz();
      if (opt.mode === 'pad') { btn(0, 1); G.drag = true } else { absTo(G.x, G.y); click(1) }
    }, 480);
  } else if (G) {
    clearTimeout(G.lp); G.n = Math.max(G.n, pts.size);
    if (G.drag) { btn(0, 0); G.drag = false }
    const [a, b] = [...pts.values()];
    G.two = { d: Math.hypot(a.x - b.x, a.y - b.y), x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, z: S.zoom }; G.two.lx = G.two.x; G.two.ly = G.two.y; G.kind = null;
  }
});
stage.addEventListener('pointermove', e => {
  if (!S || !S.fw) return;
  if (e.pointerType === 'mouse') return absTo(e.clientX, e.clientY);
  const p = pts.get(e.pointerId); if (!p || !G) return;
  const dx = e.clientX - p.x, dy = e.clientY - p.y; p.x = e.clientX; p.y = e.clientY;
  if (G.two) {
    if (pts.size < 2) return;
    const [a, b] = [...pts.values()], d = Math.hypot(a.x - b.x, a.y - b.y), x = (a.x + b.x) / 2, y = (a.y + b.y) / 2;
    if (!G.kind) { if (Math.abs(d - G.two.d) > 26) { G.kind = 'zoom'; G.two.d = d } else if (Math.hypot(x - G.two.x, y - G.two.y) > 10) G.kind = opt.mode === 'touch' && S.zoom > 1.01 ? 'pan' : 'scroll' }
    if (G.kind) { G.moved = true; S.ownPan = G.kind !== 'scroll'; if (G.kind === 'zoom') S.autoZoom = 0 }
    if (G.kind === 'zoom') { S.px += x - G.two.lx; S.py += y - G.two.ly; zoomAt(G.two.z * d / G.two.d, x, y) }
    if (G.kind === 'pan') { S.px += x - G.two.lx; S.py += y - G.two.ly; layout() }
    if (G.kind === 'scroll') { const g = opt.natural ? 3 : -3; wheel(-(x - G.two.lx) * g, (y - G.two.ly) * g) }
    G.two.lx = x; G.two.ly = y;
    return;
  }
  if (!G.moved && Math.hypot(p.x - G.x, p.y - G.y) < (G.long ? 2 : 7)) return;
  if (!G.moved) {
    G.moved = true; clearTimeout(G.lp);
    if (opt.mode === 'pad') { if (G.again && !G.drag) { btn(0, 1); G.drag = true } }
    else if (!G.long) { absTo(G.x, G.y); btn(0, 1); G.drag = true }
  }
  if (opt.mode === 'pad') {
    // Accelerazione dolce: preciso da fermo, veloce nei gesti ampi. Con lo zoom rallenta.
    const v = Math.hypot(dx, dy), g = opt.speed * (.7 + Math.min(2.4, v / 9)) * Math.max(1, 1 / Math.max(.35, S.k)) / Math.sqrt(S.zoom);
    mrx += dx * g; mry += dy * g; later();
  } else if (!G.long) absTo(p.x, p.y);
});
function up(e) {
  if (!S) return pts.clear();
  if (e.pointerType === 'mouse') return btn([0, 2, 1][e.button] ?? 0, 0);
  if (!pts.delete(e.pointerId) || !G || pts.size) return;
  clearTimeout(G.lp);
  const g = G, dt = performance.now() - g.t; G = null;
  if (g.drag) return btn(0, 0);
  if (e.type === 'pointercancel' || g.moved || g.long) return;
  if (g.two) { if (dt < 420) { if (opt.mode === 'touch') absTo(g.x, g.y); click(g.n > 2 ? 2 : 1) } return }
  if (opt.mode === 'touch') absTo(e.clientX, e.clientY);
  click(0); lastTap = { t: performance.now(), x: e.clientX, y: e.clientY };
}
stage.addEventListener('pointerup', up); stage.addEventListener('pointercancel', up);
stage.addEventListener('wheel', e => { e.preventDefault(); wheel(e.deltaX, -e.deltaY) }, { passive: false });
stage.addEventListener('contextmenu', e => e.preventDefault());

// ---------------------------------------------------------------- tastiera
const kin = $('kin'), PAD = '\u200b'.repeat(24);
let prev = PAD;
const kreset = () => { kin.value = prev = PAD; kin.setSelectionRange(PAD.length, PAD.length) };
// Sul collegamento diretto pochi byte in coda a un comando fanno recuperare prima un pacchetto perso.
const nudge = () => { const s = S, c = s && s.ch; if (c && c.link.kind === 'diretto') for (const t of [10, 20, 30]) setTimeout(() => s.ch === c && c.send('N', new Uint8Array(1)), t) };
const typed = () => { S.keyT = Date.now(); S.ownPan = false; beforeKey(S) };
function tap(k, mods = []) { typed(); send({ t: 'tap', ...k, mods: [...mods, ...S.mods] }); nudge(); clearMods() }
function clearMods() { if (S.mods.size) { S.mods.clear(); drawKeys() } }
// Confronta il testo prima e dopo: funziona anche con suggerimenti e correzione automatica.
kin.addEventListener('input', e => {
  if (!S) return;
  const now = kin.value; let i = 0;
  while (i < prev.length && i < now.length && prev[i] === now[i]) i++;
  const del = [...prev.slice(i)].length, add = now.slice(i).replaceAll('\u200b', '');
  for (let n = 0; n < del; n++) tap({ vk: 8 });
  if (add) { if (S.mods.size && [...add].length === 1 && add !== '\n') tap({ ch: add }); else { typed(); send({ t: 'text', text: add }); nudge(); clearMods(); if (/\S/.test(add)) keyT.push(performance.now()) } }
  prev = now;
  if (!e.isComposing && (now.length > 200 || now.length < 12 || now.endsWith('\n'))) kreset();
});
kin.addEventListener('compositionend', () => { if (kin.value.length > 120) setTimeout(kreset) });
kin.addEventListener('blur', () => { mark('kbd', false); setTimeout(() => { if (S && !kbdOpen()) kbdClosed() }, 60) });
kin.addEventListener('focus', () => { mark('kbd', true); if (S) { S.caret = S.pcCaret = null; S.still = 0; S.ownPan = false; S.keyT = Date.now(); send({ t: 'caret' }); setTimeout(showCaret, 450) } });

// Tastiere fisiche (Bluetooth): codice del tasto -> tasto virtuale di Windows.
const VK = { Backspace: 8, Tab: 9, Enter: 13, NumpadEnter: 13, ShiftLeft: 160, ShiftRight: 161, ControlLeft: 162, ControlRight: 163, AltLeft: 164, AltRight: 165, Pause: 19, CapsLock: 20, Escape: 27, Space: 32, PageUp: 33, PageDown: 34, End: 35, Home: 36, ArrowLeft: 37, ArrowUp: 38, ArrowRight: 39, ArrowDown: 40, PrintScreen: 44, Insert: 45, Delete: 46, MetaLeft: 91, MetaRight: 92, ContextMenu: 93, NumLock: 144, ScrollLock: 145 };
for (let i = 1; i < 13; i++) VK['F' + i] = 111 + i;
const phys = new Set();
function onKey(e, d) {
  if (!S || !S.ch || $('ask').open || $('edit').open || e.keyCode === 229 || !e.code) return;
  let vk = VK[e.code];
  const combo = e.ctrlKey || e.metaKey || (e.altKey && !e.getModifierState('AltGraph'));
  if (!vk && (combo || phys.has(e.code)) && /^(Key[A-Z]|Digit\d)$/.test(e.code)) vk = e.code.charCodeAt(e.code.length - 1);
  if (vk) { e.preventDefault(); typed(); d ? phys.add(e.code) : phys.delete(e.code); send({ t: 'vk', vk, d: d ? 1 : 0 }) }
  else if (d && e.key.length === 1 && document.activeElement !== kin) { e.preventDefault(); send({ t: 'text', text: e.key }) }
}
addEventListener('keydown', e => onKey(e, true)); addEventListener('keyup', e => onKey(e, false));
addEventListener('blur', () => { for (const c of phys) send({ t: 'vk', vk: VK[c] || c.charCodeAt(c.length - 1), d: 0 }); phys.clear() });

const MODS = [['Ctrl', 0x11], ['Alt', 0x12], ['Maiusc', 0x10], ['Win', 0x5B]];
const KEYS = [['Esc', 27], ['Tab', 9], ...MODS.map(m => [...m, 1]), ['←', 37], ['↑', 38], ['↓', 40], ['→', 39], ['Canc', 46], ['Invio', 13], ['Home', 36], ['Fine', 35], ['Pag↑', 33], ['Pag↓', 34], ['Ins', 45], ...Array.from({ length: 12 }, (_, i) => ['F' + (i + 1), 112 + i])];
function keepFocus(b) { b.addEventListener('pointerdown', e => e.preventDefault()); return b }
function toggleMod(vk) { S.mods.has(vk) ? S.mods.delete(vk) : S.mods.add(vk); drawKeys() }
function drawKeys() {
  if (!S) return;
  const k = $('keys');
  if (!k.children.length) k.append(...KEYS.map(([l, vk, mod]) => { const b = keepFocus(el('button', { textContent: l, onclick: () => mod ? toggleMod(vk) : tap({ vk }) })); b.dataset.vk = vk; return b }), keepFocus(el('button', { className: 'end', ariaLabel: 'Nascondi i tasti', onclick: () => showKeys(false) }, icon('x'))));
  for (const b of k.children) b.classList.toggle('on', S.mods.has(+b.dataset.vk));
}

function showKeys(on) { if (on) drawKeys(); else if (S) clearMods(); $('keys').hidden = !on; mark('keys', on); placeFab(); layout(); kbdOpen() && showCaret() }

// ---------------------------------------------------------------- comandi e pannelli
let panel = null;
const mark = (a, on) => document.querySelector(`[data-a=${a}]`).classList.toggle('on', on);
function closePanel() { if (panel) mark(panel, false); const was = panel; panel = null; if (was === 'pcs' && S) coolDown(); $('panel').hidden = true }
const TITLES = { pcs: 'I tuoi PC', mon: 'Monitor', cmd: 'Azioni', more: 'Opzioni', files: 'File' };
const sect = (t, ...k) => [el('h3', { textContent: t }), ...k];
const grid = (...b) => el('div', { className: 'grid' }, ...b);
const but = (t, f, on, cls) => el('button', { textContent: t, onclick: f, className: (on ? 'on ' : '') + (cls || '') });
const again = p => openPanel(p, true);
function setMon(i) { S.mon = i; S.zoom = 1; send(viewMsg()); drawMonLabel() }
function drawMonLabel() { $('monl').textContent = S.mon < 0 ? 'Tutti' : S.mons.length > 1 ? 'Monitor ' + (S.mon + 1) : 'Monitor' }
function drawMode() { $('modei').setAttribute('href', opt.mode === 'pad' ? '#i-pad' : '#i-touch'); $('model').textContent = opt.mode === 'pad' ? 'Mouse' : 'Tocco' }
function drawStats() { const e = $('stats'); if (e && S) e.textContent = `${S.host || ''} · collegamento ${S.via || ''} · aperto in ${((S.t1 || 0) / 1000).toFixed(1)} s · rete ${S.rtt ?? '–'} ms · tasto→schermo ${S.lag ?? '–'} ms · PC ${S.hg === undefined ? '–' : Math.round(S.hg) + '+' + Math.round(S.he)} ms · decoder ${S.decMs ? S.decMs.toFixed(0) : '–'} ms · ${S.kb ?? 0} kbit/s · ${S.fw}×${S.fh} · app ${APP}, PC ${S.pcv || '–'}` }

const PANELS = {
  pcs() {
    setTimeout(warmUp);
    const go = p => () => {
      if (Object.keys(S.files).length) return toast('Aspetta la fine del trasferimento');
      panel = null; $('panel').hidden = true; mark('pcs', false); // i collegamenti pronti servono a startSession
      startSession(p);
    };
    const row = p => {
      const me = p.id === S.pc.id, w = ready.get(p.id), d = me ? ['si', 'collegato'] : w && w.dot || ['', 'controllo…'];
      return el('li', {}, el('button', { className: 'pc' + (me ? ' here' : ''), disabled: me, onclick: go(p) }, el('b', { textContent: p.name }), el('small', { id: 'q' + p.id, className: d[0] }, el('i'), me ? 'Lo stai guardando' : 'ID ' + fmtId(p.id))));
    };
    return [el('ul', { className: 'swap' }, ...pcs().map(row)), grid(but('Aggiungi un PC', () => { closePanel(); endSession(); $('formTitle').scrollIntoView({ behavior: 'smooth' }); $('fid').focus() }))];
  },
  mon() {
    const s = S, r = s.mons; if (!r.length) return [el('p', { textContent: 'Nessun monitor rilevato.' })];
    const x0 = Math.min(...r.map(m => m.x)), y0 = Math.min(...r.map(m => m.y)), W = Math.max(...r.map(m => m.x + m.w)) - x0, H = Math.max(...r.map(m => m.y + m.h)) - y0;
    const box = Math.min(innerWidth - 60, 420), k = Math.min(box / W, 170 / H), map = el('div', { className: 'map' });
    map.style.width = W * k + 'px'; map.style.height = H * k + 'px';
    r.forEach((m, i) => {
      const b = el('button', { className: s.mon === i ? 'on' : '', ariaLabel: `Monitor ${i + 1}, ${m.w} per ${m.h}`, onclick: () => { setMon(i); again('mon') } }, String(i + 1), el('small', { textContent: `${m.w}×${m.h}` }));
      Object.assign(b.style, { left: (m.x - x0) * k + 'px', top: (m.y - y0) * k + 'px', width: m.w * k + 'px', height: m.h * k + 'px' }); map.append(b);
    });
    return [...sect('Tocca il monitor da vedere', map), ...(r.length > 1 ? [grid(but('Tutti insieme', () => { setMon(-1); again('mon') }, s.mon < 0), but('Successivo', () => { setMon((s.mon + 1) % r.length); again('mon') }))] : [])];
  },
  cmd() {
    const c = (t, k, m) => but(t, () => { send({ t: 'tap', ...k, mods: m }); closePanel() });
    return [...sect('Combinazioni', grid(
      but('Ctrl+Alt+Canc', () => { send({ t: 'cmd', name: 'sas' }); closePanel() }), c('Alt+Tab', { vk: 9 }, [0x12]), c('Menu Start', { vk: 0x5B }, []), c('Mostra desktop', { ch: 'd' }, [0x5B]),
      c('Vista attività', { vk: 9 }, [0x5B]), c('Gestione attività', { vk: 27 }, [0x11, 0x10]), c('Esplora file', { ch: 'e' }, [0x5B]), c('Chiudi finestra', { vk: 0x73 }, [0x12]))),
    ...sect('Modifica', grid(c('Copia', { ch: 'c' }, [0x11]), c('Incolla', { ch: 'v' }, [0x11]), c('Taglia', { ch: 'x' }, [0x11]), c('Annulla', { ch: 'z' }, [0x11]), c('Seleziona tutto', { ch: 'a' }, [0x11]), c('Trova', { ch: 'f' }, [0x11]), c('Salva', { ch: 's' }, [0x11]), c('Stamp', { vk: 0x2C }, []))),
    ...sect('Volume e musica', grid(but('Volume −', () => send({ t: 'tap', vk: 0xAE })), but('Volume +', () => send({ t: 'tap', vk: 0xAF })), but('Muto', () => send({ t: 'tap', vk: 0xAD })), but('Play / Pausa', () => send({ t: 'tap', vk: 0xB3 }))))];
  },
  more() {
    const set = (k, v) => () => { opt[k] = v; saveOpt(); send(viewMsg()); again('more') };
    const power = (t, n) => async () => { if (await ask(`${t} il PC adesso? I programmi aperti verranno chiusi.`, t)) { send({ t: 'cmd', name: n }); if (n === 'restart') S.until = Date.now() + 300000 } };
    const l = S.peers || [], drop = p => async () => { if (await ask(`Scollegare ${p.name} dal PC?`, 'Scollega')) send({ t: 'drop', id: p.id }) };
    const who = l.length > 1 ? sect(`Dispositivi collegati: ${l.length}`, el('ul', { className: 'fl' }, ...l.map(p => el('li', { className: 'peer' }, el('span', { textContent: p.name + (p.me ? ' (questo)' : '') }), ...(p.me ? [] : [but('Scollega', drop(p), false, 'warn')]))))) : [];
    return [...who, ...sect('Appunti e audio', grid(but('Invia appunti', () => sendClip(false)), but('Incolla dal telefono', () => sendClip(true)),
      but(opt.audio ? 'Audio attivo' : 'Ascolta audio', () => { opt.audio = !opt.audio; if (opt.audio) audioOn(); saveOpt(); send(viewMsg()); again('more') }, opt.audio))),
    ...sect('Qualità', grid(...Object.entries(QUAL).map(([k, q]) => but(q[0], set('q', k), opt.q === k)), but('60 fotogrammi/s', set('fps', opt.fps === 60 ? 30 : 60), opt.fps === 60))),
    ...sect('Velocità del mouse', grid(...[['Lenta', .9], ['Media', 1.4], ['Veloce', 2.2]].map(([t, v]) => but(t, set('speed', v), opt.speed === v)))),
    ...sect('Tastiera', grid(but('Segui il testo', () => { opt.follow = !opt.follow; saveOpt(); again('more') }, opt.follow))),
    ...sect('Compatibilità', grid(but('Video compatibile', set('noh264', !opt.noh264), opt.noh264), but('Usa solo la riserva', () => { opt.relay = !opt.relay; saveOpt(); again('more'); toast('Vale dal prossimo collegamento') }, opt.relay))),
    ...sect('PC', grid(but('Blocca', () => { send({ t: 'cmd', name: 'lock' }); closePanel() }), but('Riavvia', power('Riavvia', 'restart')), but('Spegni', power('Spegni', 'shutdown')), but('Disconnetti', () => endSession(), false, 'warn'))),
    el('p', { className: 'path', id: 'stats' })];
  },
  files() {
    const l = S.ls, o = [];
    if (!l) { send({ t: 'ls', path: '' }); return [el('p', { textContent: 'Carico le cartelle…' })] }
    const nav = p => { S.ls = { path: p, busy: true }; send({ t: 'ls', path: p }); again('files') };
    o.push(el('p', { className: 'path', textContent: l.path || 'File del PC' }));
    o.push(grid(...(l.path ? [but('Indietro', () => nav(l.up || ''))] : []), but(l.path ? 'Carica qui' : 'Carica in Download', () => { S.dir = l.path; $('pick').value = ''; $('pick').click() })));
    if (l.busy) o.push(el('p', { textContent: 'Carico…' })); else if (l.error) o.push(el('p', { className: 'err', textContent: l.error }));
    else {
      o.push(el('ul', { className: 'fl' }, ...(l.list || []).map(f => el('li', {}, el('button', { onclick: () => f.d ? nav(f.p) : getFile(f) }, icon(f.d ? 'dir' : 'file'), el('span', { textContent: f.n }), el('small', { textContent: f.d ? '' : size(f.s) }))))));
      if (!(l.list || []).length) o.push(el('p', { textContent: 'Cartella vuota.' }));
      if (l.more) o.push(el('p', { className: 'path', textContent: 'Mostro i primi 3000 elementi.' }));
    }
    return o;
  },
};
function openPanel(p, keep) {
  const top = keep ? $('panel').scrollTop : 0;
  if (!keep) closePanel();
  if (p === 'files' && !keep) S.ls = null;
  panel = p; $('panel').replaceChildren(el('div', { className: 'head' }, el('b', { textContent: TITLES[p] }), el('button', { ariaLabel: 'Chiudi', onclick: closePanel }, icon('x'))), ...PANELS[p]()); $('panel').hidden = false; $('panel').scrollTop = top;
  mark(p, true); drawStats();
}

// ---- pulsante mobile e ventaglio dei comandi ----
const fab = $('fab'), menu = $('menu'), FAB = 52, ITEM = 60;
let F = null;
const fabPos = () => opt.fab || { side: 'r', y: .42 };
function placeFab() {
  const f = fabPos(), [W, H] = area(), y = Math.max(6, Math.min(H - FAB - 6, f.y * innerHeight - FAB / 2));
  fab.style.transform = `translate(${f.side === 'r' ? W - FAB - 8 : 8}px,${y}px)`;
  return { x: f.side === 'r' ? W - FAB / 2 - 8 : FAB / 2 + 8, y: y + FAB / 2, side: f.side };
}
function showUi(on) { fab.hidden = !on; closeMenu(); if (on) placeFab(); else { $('keys').hidden = true; mark('keys', false) } }
function closeMenu() { menu.hidden = $('veil').hidden = true; fab.classList.remove('open'); fab.setAttribute('aria-expanded', 'false') }
function openMenu() {
  closePanel(); drawMonLabel();
  const [W, H] = area(), c = placeFab(), it = [...menu.children], n = it.length, R = 168, dir = c.side === 'r' ? -1 : 1, need = R + ITEM / 2 + 6;
  let at;
  if (H >= need * 2) {
    // Vicino ai bordi il ventaglio scivola dentro lo schermo.
    const cy = Math.max(need, Math.min(H - need, c.y));
    at = i => { const a = -Math.PI / 2 + Math.PI * i / (n - 1); return [c.x + dir * Math.cos(a) * R, cy + Math.sin(a) * R] };
  } else {
    // Poco spazio in altezza (telefono in orizzontale, tastiera aperta): griglia accanto al pulsante.
    const g = ITEM + 8, rows = Math.max(1, Math.min(4, Math.floor((H - 4) / g))), cols = Math.ceil(n / rows);
    const y0 = Math.max(ITEM / 2 + 4, Math.min(H - ITEM / 2 - 4 - (rows - 1) * g, c.y - (rows - 1) * g / 2)), dx = Math.min(g, (W - 130) / Math.max(1, cols - 1));
    at = i => [c.x + dir * (66 + Math.floor(i / rows) * dx), y0 + (i % rows) * g];
  }
  const put = (b, x, y, k) => { b.style.transform = `translate(${x - ITEM / 2}px,${y - ITEM / 2}px) scale(${k})` };
  it.forEach(b => { b.style.transition = 'none'; put(b, c.x, c.y, .3) });
  menu.hidden = $('veil').hidden = false; fab.classList.add('open'); fab.setAttribute('aria-expanded', 'true');
  menu.getBoundingClientRect();
  it.forEach((b, i) => { b.style.transition = ''; put(b, ...at(i), 1) });
}
fab.addEventListener('pointerdown', e => { e.preventDefault(); fab.setPointerCapture(e.pointerId); F = { x: e.clientX, y: e.clientY }; fab.classList.add('hold') });
fab.addEventListener('pointermove', e => {
  if (!F || (!F.moved && Math.hypot(e.clientX - F.x, e.clientY - F.y) < 8)) return;
  if (!F.moved) { F.moved = true; closeMenu() }
  fab.style.transform = `translate(${e.clientX - FAB / 2}px,${e.clientY - FAB / 2}px)`;
});
const fabUp = e => {
  fab.classList.remove('hold'); const f = F; F = null; if (!f) return;
  if (f.moved) { opt.fab = { side: e.clientX > innerWidth / 2 ? 'r' : 'l', y: e.clientY / innerHeight }; saveOpt(); placeFab() }
  else if (e.type === 'pointerup') menu.hidden ? openMenu() : closeMenu();
};
fab.addEventListener('pointerup', fabUp); fab.addEventListener('pointercancel', fabUp);
fab.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); e.stopPropagation(); menu.hidden ? openMenu() : closeMenu() } });
$('veil').addEventListener('pointerdown', e => { e.preventDefault(); closeMenu() });
menu.addEventListener('pointerdown', e => e.preventDefault()); // la tastiera resta aperta
menu.onclick = e => {
  const b = e.target.closest('button'), a = b && b.dataset.a; if (!a || !S) return;
  closeMenu();
  if (a === 'kbd') { if (kbdOpen()) kin.blur(); else { kreset(); kin.focus(); A && A.keyboard() } }
  else if (a === 'keys') showKeys($('keys').hidden);
  else if (a === 'mode') { opt.mode = opt.mode === 'pad' ? 'touch' : 'pad'; saveOpt(); drawMode(); toast(opt.mode === 'pad' ? 'Mouse: il dito muove il puntatore, tocca per fare clic' : 'Tocco: fai clic dove tocchi') }
  else if (a === 'quit') askQuit();
  else { kin.blur(); openPanel(a) }
};
const askQuit = () => ask('Chiudere il collegamento con il PC?', 'Disconnetti').then(y => y && endSession());
// Tasto Indietro di Android: chiude prima i pannelli, poi chiede se disconnettere.
window.goBack = () => {
  if ($('ask').open) { $('ask').close(''); return true }
  if ($('edit').open) { $('edit').close(); return true }
  if (!S) return false;
  if (!menu.hidden) closeMenu(); else if (panel) closePanel(); else if (kbdOpen()) kin.blur(); else if (!$('keys').hidden) showKeys(false);
  else if (!S.live) endSession(); else askQuit();
  return true;
};

async function sendClip(paste) {
  let t = ''; try { t = A ? A.clipGet() : await navigator.clipboard.readText() } catch { /* negato */ }
  if (!t) return toast('Gli appunti del telefono sono vuoti');
  if (t.length > 200000) return toast('Testo troppo lungo');
  S.pasting = paste; send({ t: 'clip', text: t }); closePanel();
}

// ---------------------------------------------------------------- audio (IMA ADPCM 24 kHz)
const IDX = [-1, -1, -1, -1, 2, 4, 6, 8], STEP = [7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45, 50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143, 157, 173, 190, 209, 230, 253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767];
function audioOn() { if (S && !S.ac) S.ac = new AudioContext({ latencyHint: 'interactive' }); S && S.ac.resume() }
function adpcm(m) {
  let p = (m[1] << 8 | m[2]) << 16 >> 16, i = m[3]; const out = new Float32Array((m.length - 4) * 2);
  for (let n = 0; n < out.length; n++) {
    const b = m[4 + (n >> 1)], c = n & 1 ? b >> 4 : b & 15, st = STEP[i];
    let d = st >> 3; if (c & 4) d += st; if (c & 2) d += st >> 1; if (c & 1) d += st >> 2;
    p = Math.max(-32768, Math.min(32767, c & 8 ? p - d : p + d)); i = Math.max(0, Math.min(88, i + IDX[c & 7])); out[n] = p / 32768;
  }
  return out;
}
function onAudio(s, m) {
  audioOn();
  const d = adpcm(m), b = s.ac.createBuffer(1, d.length, 24000); b.copyToChannel(d, 0);
  const n = s.ac.createBufferSource(); n.buffer = b; n.connect(s.ac.destination);
  const t = s.ac.currentTime;
  if (!s.at || s.at < t + .01) s.at = t + .09; else if (s.at > t + .6) return;
  n.start(s.at); s.at += b.duration; s.na = (s.na || 0) + 1;
}

// ---------------------------------------------------------------- file
const size = n => n < 1024 ? n + ' B' : n < 1048576 ? (n / 1024).toFixed(0) + ' kB' : n < 1073741824 ? (n / 1048576).toFixed(1) + ' MB' : (n / 1073741824).toFixed(2) + ' GB';
let fid = 1;
function getFile(f) { const id = fid++; S.files[id] = { name: f.n, size: f.s, got: 0, parts: [], down: true }; send({ t: 'get', id, path: f.p }); toast('Scarico ' + f.n) }
const prog = (f, n) => { const now = Date.now(); if (now - (f.pt || 0) > 400) { f.pt = now; toast(`${f.down ? 'Scarico' : 'Invio'} ${f.name}: ${f.size ? Math.floor(n / f.size * 100) : 100}%`) } };
function onFileData(s, m) {
  const id = new DataView(m.buffer, m.byteOffset).getUint32(1), f = s.files[id]; if (!f) return;
  const d = m.subarray(5); f.got += d.length;
  if (A) { if (!A.saveChunk(f.sid, btoa(String.fromCharCode.apply(null, d.subarray(0, 12000))) ) || (d.length > 12000 && !A.saveChunk(f.sid, btoa(String.fromCharCode.apply(null, d.subarray(12000)))))) { send({ t: 'cancel', id }); A.saveEnd(f.sid, false); delete s.files[id]; return toast('Memoria del telefono piena') } }
  else f.parts.push(d.slice());
  prog(f, f.got);
}
function onFileJson(s, j) {
  const f = s.files[j.id]; if (!f) return;
  switch (j.t) {
    case 'fbegin': f.size = j.size; if (A && (f.sid = A.saveBegin(j.name)) < 0) { send({ t: 'cancel', id: j.id }); delete s.files[j.id]; toast('Non posso salvare sul telefono') } break;
    case 'fend':
      if (A) A.saveEnd(f.sid, true); else { const a = el('a', { href: URL.createObjectURL(new Blob(f.parts)), download: f.name }); a.click(); setTimeout(() => URL.revokeObjectURL(a.href), 9000) }
      delete s.files[j.id]; toast(`${f.name} salvato in Download`, 4000); break;
    case 'putok': pump(s, j.id, f); break;
    case 'putack': f.acked = Math.max(f.acked || 0, f.size - j.left); f.wake && f.wake(); break;
    case 'putend': delete s.files[j.id]; toast(`${f.name} inviato: ${j.path}`, 4000); if (s.ls && s.ls.path && panel === 'files') send({ t: 'ls', path: s.ls.path }); f.done(); break;
    case 'ferr': if (A && f.sid >= 0) A.saveEnd(f.sid, false); delete s.files[j.id]; toast(`${f.name}: ${j.text}`, 4000); f.wake && f.wake(); f.done && f.done(); break;
  }
}
function failFiles(s) { for (const id in s.files) { const f = s.files[id]; if (A && f.sid >= 0) A.saveEnd(f.sid, false); f.wake && f.wake(); f.done && f.done(); } if (Object.keys(s.files).length) toast('Trasferimento interrotto'); s.files = {} }
$('pick').onchange = async e => {
  const s = S, dir = s && s.dir || '';
  for (const file of [...e.target.files]) {
    if (S !== s || !s.ch) return;
    await new Promise(done => { const id = fid++; s.files[id] = { name: file.name, size: file.size, file, done }; send({ t: 'put', id, name: file.name, size: file.size, path: dir }) });
  }
};
async function pump(s, id, f) {
  const h = new Uint8Array(4); new DataView(h.buffer).setUint32(0, id);
  for (let o = 0; o < f.size; o += 14000) {
    while (s.files[id] && o - (f.acked || 0) > 400000) await new Promise(r => { f.wake = r; setTimeout(r, 1000) });
    if (!s.files[id] || !s.ch) return;
    let d; try { d = new Uint8Array(await f.file.slice(o, o + 14000).arrayBuffer()) } catch { send({ t: 'cancel', id }); delete s.files[id]; toast('File non leggibile'); return f.done() }
    s.ch.send('F', cat(h, d)); prog(f, o);
  }
}

drawMode(); drawHome(); warmUp();
