'use strict';
const $ = s => document.querySelector(s);
const text = (el, s) => { el.textContent = s; };
let ws, hello = {}, st = {}, seq = 0, retry = 1000, viewing = false, control = false, logging = false, leaving = false;
const waiting = new Map();

function show(app) { $('#login').hidden = app; $('#app').hidden = !app; if (!app) $('#login [name=user]').focus(); }
function say(s, bad) { const m = $('#msg'); text(m, s); m.className = bad ? 'err' : ''; }

async function connect() {
  const s = new WebSocket('wss://' + location.host + '/ws');
  s.binaryType = 'arraybuffer';
  let opened = false;
  s.onopen = () => { opened = true; retry = 1000; show(true); $('#link').classList.add('on'); if (logging) cmd('log.start'); };
  s.onmessage = e => typeof e.data === 'string' ? message(JSON.parse(e.data)) : frame(e.data);
  s.onclose = async () => {
    $('#link').classList.remove('on');
    for (const w of waiting.values()) w({ ok: false, error: 'Bağlantı kesildi.' });
    waiting.clear();
    viewEnded();
    if (leaving) return;
    if (!opened) {
      // Refused, or away: the page itself says which.
      let up = false;
      try { up = (await fetch('/', { cache: 'no-store' })).ok; } catch { }
      if (up) return show(false);
    }
    if (!$('#app').hidden) say('Kiosk ile bağlantı yok, yeniden deneniyor…', true);
    setTimeout(connect, retry);
    retry = Math.min(retry * 2, 10000);
  };
  ws = s;
}

function cmd(name, args = {}) {
  return new Promise(done => {
    if (!ws || ws.readyState !== 1) return done({ ok: false, error: 'Bağlantı yok.' });
    const id = String(++seq);
    waiting.set(id, done);
    ws.send(JSON.stringify({ type: 'cmd', id, name, args }));
  });
}
async function run(name, args, ok = 'Tamam.') {
  say('Gönderildi…');
  const r = await cmd(name, args);
  say(r.ok ? ok : (r.error || 'Olmadı.'), !r.ok);
  return r.ok;
}

function message(m) {
  switch (m.type) {
    case 'hello': hello = m; fillForms(); draw(); say(''); break;
    case 'state': st = m; draw(); break;
    case 'result': { const w = waiting.get(m.id); waiting.delete(m.id); if (w) w(m); break; }
    case 'log': addLog(m.lines || []); break;
    case 'view': text($('#vstat'), m.status === 'unavailable' ? 'Bu oturum yedek istemciyle açık; ekranı gösterilemiyor.' : ''); break;
    case 'pointer': { const p = $('#ptr'); p.hidden = control; p.style.left = m.x / 655.35 + '%'; p.style.top = m.y / 655.35 + '%'; break; }
  }
}

function fillForms() {
  $('#accform').user.value = hello.user || '';
  $('#portform').panel.value = hello.panelPort; $('#portform').ssh.value = hello.sshPort;
  $('#allowform').allow.value = hello.allow || '';
}
const when = t => new Date(t * 1000).toLocaleString('tr-TR');
function list(dl, rows) {
  dl.replaceChildren(...rows.filter(r => r[1]).flatMap(([k, v]) => {
    const a = document.createElement('dt'), b = document.createElement('dd'); text(a, k); text(b, v); return [a, b];
  }));
}
function draw() {
  if (!st.display) return;
  const s = st.session, n = st.network, d = st.display, u = st.update, h = st.ssh;
  text($('#who'), [n.address, hello.model].filter(Boolean).join(' · '));
  $('#default-warn').hidden = !hello.defaultAccount;
  list($('#info'), [
    ['Oturum', s ? `${s.user} → ${s.server}, ${when(s.since)}` : 'yok'],
    ['Kiosk', { list: 'açılış ekranında', connecting: 'bağlanıyor', session: 'oturumda', dialog: 'ayar ekranında' }[st.screen]],
    ['Sürüm', hello.version + (hello.installed ? ' · diske kurulu' : ' · USB/CD')],
    ['Model', hello.model], ['MAC', hello.mac], ['Çekirdek', hello.kernel],
    ['Grafik', hello.safeGraphics ? 'güvenli grafik (sürücüsüz)' : hello.gpu],
    ['Açılış', when(hello.started)],
    ['İzleyen', st.viewer && st.viewer.by],
  ]);
  $('#b-disc').disabled = !s;

  const jacks = st.sound.jacks || [];
  text($('#jacks'), jacks.length ? jacks.map(j => `${j.name}: ${j.plugged ? 'fiş takılı' : 'boş'}`).join(' · ')
    : 'Bu kiosk yuvalardaki fişi bildirmiyor.');
  const outs = [{ key: '', kind: 'Otomatik', name: '' }, ...(st.sound.outputs || [])];
  $('#outputs').replaceChildren(...outs.map(o => {
    const row = document.createElement('div'), l = document.createElement('span'), t = document.createElement('button'), k = document.createElement('button');
    row.className = 'out';
    const notes = [o.monitor && 'hoparlörlü monitör', o.key === st.sound.saved && 'kayıtlı', o.key && o.key === st.sound.active && 'kullanılan'].filter(Boolean);
    text(l, [o.kind, o.name].filter(Boolean).join(' · ') + (notes.length ? ` (${notes.join(', ')})` : ''));
    text(t, 'Test sesi'); t.onclick = () => run('sound.test', { key: o.key }, 'Test sesi çalındı.');
    text(k, 'Kaydet'); k.disabled = o.key === st.sound.saved; k.onclick = () => run('sound.set', { key: o.key }, 'Kaydedildi.');
    row.append(l, t, k); return row;
  }));

  text($('#disp'), `Şu an ${d.now}.` + (d.blind ? ' Monitör kendini tanıtmıyor (EDID yok).' : '') + (hello.driverOff ? ' Ekran kartı güvenli grafikte.' : ''));
  const sel = $('#mode');
  if (document.activeElement !== sel && sel.dataset.v !== JSON.stringify([d.choices, d.saved])) {
    sel.dataset.v = JSON.stringify([d.choices, d.saved]);
    sel.replaceChildren(...d.choices.map(c => new Option((c || 'Otomatik') + (c === d.saved ? ' (kayıtlı)' : ''), c, false, c === d.saved)));
  }
  $('#b-keep').hidden = !d.trial;

  text($('#net'), `${n.iface}: ${n.address || 'adres yok'} (${n.mode === 'static' ? 'sabit' : 'DHCP'})` + (n.trial ? ' · yeni ayar deneniyor' : ''));
  const f = $('#netform');
  if (!f.dataset.ready) {
    f.dataset.ready = 1; f.mode.value = n.mode;
    const [ip, bits] = (n.address || '').split('/');
    f.address.value = ip || ''; f.mask.value = bits || '24'; f.gateway.value = n.gateway || ''; f.dns.value = (n.dns || []).join(' ');
    staticShown();
  }
  text($('#upd'), `Kurulu: ${u.current}` + (u.latest ? ` · son: ${u.latest}` : '') +
    (u.busy ? (u.total > 0 ? ` · indiriliyor ${u.done}/${u.total} MB` : ' · çalışıyor…') : u.available ? ' · yeni sürüm var' : u.checked ? ' · güncel' : '') + (u.error ? ` · ${u.error}` : ''));
  $('#b-upd').hidden = !u.available || u.busy;
  text($('#ssh'), h.open ? `Açık: ssh -p ${h.port} ${h.user}@${location.hostname} · ${when(h.until)} saatinde kapanır · ${h.connections} bağlantı · ${h.fingerprint}`
    : `Kapalı. Açılınca port ${hello.sshPort}; hesap ve port içeriden "sc-panel" komutuyla da değişir.`);
  $('#b-sshc').disabled = !h.open;
}

/* ── Screen ── */
let decoding = false;
async function frame(buf) {
  if (!viewing || decoding || new Uint8Array(buf, 0, 1)[0] !== 1) return;
  decoding = true;
  try {
    const bmp = await createImageBitmap(new Blob([new Uint8Array(buf, 5)], { type: 'image/jpeg' }));
    const c = $('#cv');
    if (c.width !== bmp.width || c.height !== bmp.height) { c.width = bmp.width; c.height = bmp.height; }
    c.getContext('2d').drawImage(bmp, 0, 0); bmp.close();
  } catch { }
  decoding = false;
}
async function view(ctl) {
  if (!await run('screen.start', { control: ctl, maxWidth: 1600 }, ctl ? 'İzleniyor ve yönetiliyor.' : 'İzleniyor.')) return;
  viewing = true; control = ctl;
  for (const [id, hide] of [['#stage', false], ['#b-view', true], ['#b-ctl', true], ['#b-stop', false], ['#b-full', false], ['#b-cad', !ctl]]) $(id).hidden = hide;
  $('#cv').focus();
}
function viewEnded() {
  if (!viewing) return;
  viewing = control = false;
  for (const [id, hide] of [['#stage', true], ['#b-view', false], ['#b-ctl', false], ['#b-stop', true], ['#b-full', true], ['#b-cad', true], ['#ptr', true]]) $(id).hidden = hide;
  text($('#vstat'), '');
}
function input(o) { if (control && ws.readyState === 1) ws.send(JSON.stringify({ type: 'input', ...o })); }
function at(e) {
  const r = $('#cv').getBoundingClientRect(), k = (v, n) => Math.max(0, Math.min(65535, Math.round(v / n * 65535)));
  return { x: k(e.clientX - r.left, r.width), y: k(e.clientY - r.top, r.height) };
}
// KeyboardEvent.code to Linux keycode: the key's place, whatever the layout.
const KEYS = {};
const run1 = (from, names) => names.split(' ').forEach((n, i) => { if (n !== '-') KEYS[n] = from + i; });
run1(1, 'Escape Digit1 Digit2 Digit3 Digit4 Digit5 Digit6 Digit7 Digit8 Digit9 Digit0 Minus Equal Backspace Tab KeyQ KeyW KeyE KeyR KeyT KeyY KeyU KeyI KeyO KeyP BracketLeft BracketRight Enter ControlLeft KeyA KeyS KeyD KeyF KeyG KeyH KeyJ KeyK KeyL Semicolon Quote Backquote ShiftLeft Backslash KeyZ KeyX KeyC KeyV KeyB KeyN KeyM Comma Period Slash ShiftRight NumpadMultiply AltLeft Space CapsLock F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 NumLock ScrollLock Numpad7 Numpad8 Numpad9 NumpadSubtract Numpad4 Numpad5 Numpad6 NumpadAdd Numpad1 Numpad2 Numpad3 Numpad0 NumpadDecimal - - IntlBackslash F11 F12');
run1(96, 'NumpadEnter ControlRight NumpadDivide PrintScreen AltRight - Home ArrowUp PageUp ArrowLeft ArrowRight End ArrowDown PageDown Insert Delete');
run1(125, 'MetaLeft MetaRight ContextMenu');
const cv = $('#cv');
let last = 0;
cv.onmousemove = e => { const t = performance.now(); if (t - last > 15) { last = t; input({ kind: 'move', ...at(e) }); } };
cv.onmousedown = e => { if (!control) return; e.preventDefault(); cv.focus(); input({ kind: 'button', button: [1, 3, 2][e.button], down: true, ...at(e) }); };
addEventListener('mouseup', e => { if (control && (e.target === cv || e.buttons === 0)) input({ kind: 'button', button: [1, 3, 2][e.button], down: false, ...at(e) }); });
cv.oncontextmenu = e => control && e.preventDefault();
cv.addEventListener('wheel', e => { if (!control) return; e.preventDefault(); input({ kind: 'wheel', notches: e.deltaY > 0 ? -1 : 1 }); }, { passive: false });
const held = new Set();
for (const [ev, down] of [['keydown', true], ['keyup', false]]) cv.addEventListener(ev, e => {
  const code = KEYS[e.code];
  if (!control || !code) return;
  e.preventDefault(); down ? held.add(code) : held.delete(code);
  input({ kind: 'key', code, down });
});
cv.onblur = () => { for (const code of held) input({ kind: 'key', code, down: false }); held.clear(); };

/* ── Log ── */
function addLog(lines) {
  const p = $('#log'), end = p.scrollTop + p.clientHeight > p.scrollHeight - 30;
  p.append(lines.join('\n') + '\n');
  while (p.childNodes.length > 1500) p.firstChild.remove();
  if (end) p.scrollTop = p.scrollHeight;
}

/* ── Buttons ── */
document.querySelectorAll('[data-cmd]').forEach(b => { b.onclick = () => { if (!b.dataset.ask || confirm(b.dataset.ask)) run(b.dataset.cmd); }; });
$('#b-mode').onclick = () => confirm('Kiosk bu çözünürlükle yeniden başlasın mı? Açık oturum kesilir.') && run('display.set', { mode: $('#mode').value }, 'Yeniden başlatılıyor. Açılınca yeniden girip “kalsın” deyin.');
$('#b-upd').onclick = () => confirm('Yeni sürüm kurulsun mu?' + ($('#idle').checked ? '' : ' Bitince kiosk yeniden başlar, açık oturum kesilir.')) && run('update.apply', { idle: $('#idle').checked }, 'Kuruluyor.');
$('#updform').onsubmit = async e => {
  e.preventDefault(); const f = e.target.file.files[0], b = e.target.querySelector('button');
  b.disabled = true; say('Dosya denetleniyor…');
  try {
    const sum = [...new Uint8Array(await crypto.subtle.digest('SHA-256', await f.arrayBuffer()))].map(x => x.toString(16).padStart(2, '0')).join('');
    say('Gönderiliyor; ilerleme “Güncelleme” bölümünde.');
    const r = await fetch('/update', { method: 'POST', headers: { 'X-SHA256': sum, 'X-When': $('#idle').checked ? 'idle' : 'now' }, body: f });
    const t = (await r.text()).trim();
    say(r.ok ? `${t} kuruldu. Kiosk yeni sürümle yeniden başlayacak.` : t, !r.ok);
  } catch { say('Gönderilemedi: bağlantı kesildi ya da dosya okunamadı.', true); }
  b.disabled = false;
};
$('#b-detect').onclick = async () => {
  say('Donanım taranıyor…');
  const r = await cmd('hardware.detect');
  say(r.ok ? 'Donanım yeniden tarandı.' : r.error, !r.ok);
  if (r.ok) { $('#hw').hidden = false; text($('#hw'), r.data.lines.join('\n')); }
};
const KINDS = { disk: 'Disk', network: 'Ağ', graphics: 'Ekran kartı', sound: 'Ses', memory: 'Bellek', bridge: 'Köprü', serial: 'Seri', system: 'Sistem', bus: 'Veri yolu', wireless: 'Kablosuz', signal: 'Sinyal', input: 'Klavye/fare', camera: 'Kamera', printer: 'Yazıcı', 'smart card': 'Akıllı kart' };
const STATUS = {
  works: 'Çalışıyor', none: 'Sürücü gerekmez', missing: 'Çalışmıyor: bu çekirdekte sürücüsü yok',
  nottaken: 'Çalışmıyor: sürücüsü var ama aygıtı alamadı; nedeni aşağıdaki iletilerde olabilir',
  safe: 'Kapalı: güvenli grafik. “Ekran kartını yeniden algıla” sürücüyü yeniden dener',
};
const BAD = ['nottaken', 'missing', 'safe'];
function drawDrivers(list) {
  list.sort((a, b) => BAD.includes(b.status) - BAD.includes(a.status) || (a.status === 'none') - (b.status === 'none'));
  $('#drivers').replaceChildren(...list.map(d => {
    const row = document.createElement('div'), det = document.createElement('details'), sum = document.createElement('summary'), pre = document.createElement('pre'), b = document.createElement('button');
    row.className = 'out';
    text(sum, `${KINDS[d.kind] || 'Aygıt'} · ${d.name}${d.driver ? ' · ' + d.driver : ''} — ${STATUS[d.status] || d.status}`);
    if (BAD.includes(d.status)) sum.className = 'err';
    text(pre, `${d.id}\n` + ((d.log || []).join('\n') || 'Çekirdek bu aygıt için ileti yazmamış.'));
    det.open = d.status === 'nottaken'; det.append(sum, pre);
    text(b, 'Sürücüyü yeniden başlat'); b.disabled = !d.restart;
    b.onclick = () => confirm(`${d.name} sürücüsü yeniden başlatılsın mı? Aygıt birkaç saniye çalışmaz` + (['network', 'wireless'].includes(d.kind) ? ', panel bağlantısı da kesilir.' : '.')) && drivers('drivers.restart', { key: d.id });
    row.append(det, b); return row;
  }));
}
async function drivers(name, args) {
  say('Bekleyin…');
  const r = await cmd(name, args);
  say(r.ok ? 'Tamam.' : r.error, !r.ok);
  if (r.ok) drawDrivers(r.data.devices || []);
}
$('#b-drv').onclick = () => drivers('drivers.list');
$('#b-keep').onclick = () => run('display.keep', {}, 'Çözünürlük kaydedildi.');
$('#b-ssh').onclick = () => run('ssh.open', { minutes: +$('#minutes').value }, 'SSH açıldı.');
$('#b-view').onclick = () => view(false);
$('#b-ctl').onclick = () => view(true);
$('#b-stop').onclick = () => { cmd('screen.stop'); viewEnded(); say(''); };
$('#b-full').onclick = () => { $('#stage').requestFullscreen(); cv.focus(); };
$('#b-cad').onclick = () => { for (const down of [true, false]) for (const code of [29, 56, 111]) input({ kind: 'key', code, down }); cv.focus(); };
$('#b-log').onclick = () => {
  logging = !logging; $('#log').hidden = !logging; text($('#b-log'), logging ? 'Gizle' : 'Göster');
  if (logging) { $('#log').replaceChildren(); cmd('log.start'); } else cmd('log.stop');
};
function staticShown() { $('#static-fields').hidden = $('#netform').mode.value !== 'static'; }
$('#netform').onchange = staticShown;
$('#netform').onsubmit = e => {
  e.preventDefault(); const f = e.target;
  if (!confirm('Ağ ayarı değişsin mi? Panele yeni adresten 3 dakika içinde girmezseniz eskisine döner.')) return;
  run('network.set', { mode: f.mode.value, address: f.address.value, mask: f.mask.value, gateway: f.gateway.value, dns: f.dns.value.split(/[\s,]+/).filter(Boolean) },
    f.mode.value === 'static' ? `Uygulanıyor. Şimdi https://${f.address.value}:${location.port} adresinden girin.` : 'Uygulanıyor. Kioskun alacağı yeni adresten girin.');
};
$('#accform').onsubmit = async e => {
  e.preventDefault(); const f = e.target;
  if (f.password.value !== f.again.value) return say('İki yeni parola aynı değil.', true);
  if (await run('account.set', { current: f.current.value, user: f.user.value, password: f.password.value }, 'Hesap değişti. Yeniden giriş yapın.')) f.reset();
};
$('#portform').onsubmit = async e => {
  e.preventDefault(); const f = e.target, port = f.panel.value;
  if (await run('ports.set', { current: f.current.value, panelPort: +port, sshPort: +f.ssh.value }, 'Portlar değişti.') && port !== (location.port || '443')) {
    leaving = true; setTimeout(() => { location.href = `https://${location.hostname}:${port}/`; }, 2000);
  }
};
$('#allowform').onsubmit = e => { e.preventDefault(); run('allow.set', { allow: e.target.allow.value }, 'Kaydedildi.'); };
$('#login').onsubmit = async e => {
  e.preventDefault(); const f = e.target; text($('#login-msg'), '');
  let r;
  try {
    r = await fetch('/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ user: f.user.value, password: f.password.value }) });
  } catch { return text($('#login-msg'), 'Kioska ulaşılamıyor. 5 yanlış denemeden sonra 15 dakika beklemek gerekir.'); }
  f.password.value = '';
  if (r.ok) connect(); else text($('#login-msg'), 'Kullanıcı adı ya da parola yanlış.');
};
$('#logout').onclick = async () => { leaving = true; await fetch('/logout', { method: 'POST' }); location.reload(); };
connect();
