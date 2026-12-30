'use strict';
/* 口袋麥手機端：連線資訊全部來自 QR code 的 # 後段，不會送到任何伺服器。
   格式：#1.<ufrag>.<pwd>.<DTLS 指紋 base64url>.<port>.<IPv4 十六進位，以 - 分隔>.<電腦名稱 base64url> */
const $ = id => document.getElementById(id);
const KEY = 'koudai-link';

function b64(s) {
  s = s.replace(/-/g, '+').replace(/_/g, '/');
  return Uint8Array.from(atob(s), c => c.charCodeAt(0));
}

function parseLink(raw) {
  try {
    const p = raw.replace(/^#/, '').split('.');
    if (p[0] !== '1' || p.length < 7) return null;
    const port = Number(p[4]);
    if (!/^[A-Za-z0-9]{4,32}$/.test(p[1]) || !/^[A-Za-z0-9]{22,64}$/.test(p[2])) return null;
    if (!Number.isInteger(port) || port < 1 || port > 65535) return null;
    const fp = b64(p[3]);
    if (fp.length !== 32) return null;
    const ips = p[5].split('-').filter(h => /^[0-9a-f]{8}$/.test(h))
      .map(h => h.match(/../g).map(x => parseInt(x, 16)).join('.'));
    if (!ips.length) return null;
    return {
      ufrag: p[1], pwd: p[2], port, ips,
      fp: [...fp].map(b => b.toString(16).padStart(2, '0').toUpperCase()).join(':'),
      name: new TextDecoder().decode(b64(p[6])),
    };
  } catch { return null; }
}

function store(v) { try { localStorage.setItem(KEY, v); } catch {} }
function load() { try { return localStorage.getItem(KEY) || ''; } catch { return ''; } }

let link = null;
let stream = null, pc = null, dc = null, lock = null, meter = null;
let phase = 'idle';         // idle | asking | connecting | live | lost
let muted = false, retry = 0, timer = 0, failText = '';

function readLink() {
  const fromHash = parseLink(location.hash);
  if (fromHash) store(location.hash);
  link = fromHash || parseLink(load());
}

function draw() {
  const mic = $('mic');
  $('pc').textContent = link ? link.name : '';
  $('opts').hidden = !link;
  mic.hidden = !link;
  mic.disabled = phase === 'asking' || phase === 'connecting';
  mic.className = phase === 'live' ? (muted ? 'muted' : 'live') : '';
  $('stopRow').hidden = phase === 'idle' || phase === 'asking';
  const say = (btn, title, hint) => {
    mic.textContent = btn; $('title').textContent = title; $('hint').textContent = hint;
  };
  if (!link) return say('', '請掃描電腦上的 QR code', '在電腦開啟口袋麥，用 iPhone 的「相機」掃描畫面上的 QR code。');
  if (phase === 'asking') return say('等待允許', '請允許使用麥克風', '在跳出的視窗點「允許」。');
  if (phase === 'connecting') return say('連線中', `正在連到 ${link.name}`, '手機和電腦要在同一個 Wi-Fi。');
  if (phase === 'lost') return say('重試', '連不到電腦', '確認電腦上的口袋麥開著，而且手機和電腦在同一個 Wi-Fi。換過網路的話，請重新掃描 QR code。');
  if (phase === 'live' && muted) return say('取消靜音', '已靜音', '電腦現在收不到聲音。');
  if (phase === 'live') return say('靜音', '電腦正在收音', '可以切到別的 App。請不要關閉這個分頁。');
  say('開始', failText || '用這支手機當麥克風', failText ? '' : `聲音只會傳到 ${link.name}。`);
}

function micConstraints() {
  const nr = $('nr').checked;
  return { audio: { channelCount: 1, echoCancellation: nr, noiseSuppression: nr, autoGainControl: nr } };
}

function micError(e) {
  if (e && e.name === 'NotAllowedError') return '沒有麥克風權限。請點網址列左側的圖示，開啟「網站設定」，把麥克風改成「允許」。';
  if (e && e.name === 'NotFoundError') return '這台裝置找不到麥克風。';
  return '麥克風無法開啟。請關閉正在使用麥克風的 App 後再試一次。';
}

async function grab() {
  const s = await navigator.mediaDevices.getUserMedia(micConstraints());
  const t = s.getAudioTracks()[0];
  t.enabled = !muted;
  t.onended = () => { if (stream === s) { stop(); failText = '麥克風被系統停用了，請再按一次開始。'; draw(); } };
  return s;
}

function startMeter() {
  stopMeter();
  const AC = window.AudioContext || window.webkitAudioContext;
  if (!AC || !stream) return;
  const ctx = new AC(), an = ctx.createAnalyser();
  an.fftSize = 512;
  ctx.createMediaStreamSource(stream).connect(an);
  const buf = new Uint8Array(an.fftSize);
  const id = setInterval(() => {
    if (document.hidden) return;
    an.getByteTimeDomainData(buf);
    let sum = 0;
    for (const v of buf) sum += (v - 128) ** 2;
    const db = 20 * Math.log10(Math.sqrt(sum / buf.length) / 128 + 1e-5);
    $('mic').style.setProperty('--lv', Math.max(0, Math.min(1, (db + 55) / 45)).toFixed(3));
  }, 90);
  meter = () => { clearInterval(id); ctx.close().catch(() => {}); };
}
function stopMeter() { if (meter) meter(); meter = null; }

// 不需要信令伺服器：電腦端是 ICE-lite，answer 直接用 QR 內的資訊在手機上組出來。
function buildAnswer(offer) {
  const m = offer.match(/a=rtpmap:(\d+) opus\/48000\/2/i);
  if (!m) throw new Error('瀏覽器不支援 Opus');
  const pt = m[1];
  const mids = [...offer.matchAll(/^a=mid:(\S+)/gm)].map(x => x[1]);
  const common = [
    'c=IN IP4 0.0.0.0', `a=ice-ufrag:${link.ufrag}`, `a=ice-pwd:${link.pwd}`,
    `a=fingerprint:sha-256 ${link.fp}`, 'a=setup:passive',
  ];
  const cands = link.ips.map((ip, i) =>
    `a=candidate:${i + 1} 1 udp ${2130706431 - i * 256} ${ip} ${link.port} typ host`);
  return [
    'v=0', 'o=- 1 1 IN IP4 0.0.0.0', 's=-', 't=0 0', 'a=ice-lite', `a=group:BUNDLE ${mids.join(' ')}`,
    `m=audio 9 UDP/TLS/RTP/SAVPF ${pt}`, ...common, `a=mid:${mids[0]}`, 'a=recvonly', 'a=rtcp-mux',
    `a=rtpmap:${pt} opus/48000/2`, `a=fmtp:${pt} minptime=10;useinbandfec=1;maxaveragebitrate=64000`,
    ...cands, 'a=end-of-candidates',
    'm=application 9 UDP/DTLS/SCTP webrtc-datachannel', ...common, `a=mid:${mids[1]}`,
    'a=sctp-port:5000', 'a=max-message-size:16384', '',
  ].join('\r\n');
}

function send(o) { if (dc && dc.readyState === 'open') dc.send(JSON.stringify(o)); }

function closePc() {
  clearTimeout(timer);
  const old = pc;
  pc = dc = null;
  if (old) { old.onconnectionstatechange = null; old.close(); }
}

async function connect() {
  closePc();
  phase = 'connecting'; draw();
  const me = pc = new RTCPeerConnection({ iceServers: [], bundlePolicy: 'max-bundle' });
  me.addTransceiver(stream.getAudioTracks()[0], { direction: 'sendonly', streams: [stream] });
  const ch = dc = me.createDataChannel('ctl', { negotiated: true, id: 0 });
  ch.onopen = () => {
    if (pc !== me) return;
    send({ t: 'hello', name: /iPad/.test(navigator.userAgent) ? 'iPad' : /iPhone/.test(navigator.userAgent) ? 'iPhone' : '手機' });
    send({ t: 'mute', on: muted });
  };
  ch.onmessage = e => {
    if (pc !== me) return;
    let m; try { m = JSON.parse(e.data); } catch { return; }
    if (m.t === 'bye') { stop(); failText = m.why === 'replaced' ? '已改用另一支手機。' : '電腦已中斷連線。'; draw(); }
  };
  me.onconnectionstatechange = () => {
    if (pc !== me) return;
    const s = me.connectionState;
    if (s === 'connected') { clearTimeout(timer); retry = 0; phase = 'live'; draw(); }
    else if (s === 'failed' || s === 'closed') again();
    else if (s === 'disconnected') { clearTimeout(timer); timer = setTimeout(again, 3000); }
  };
  timer = setTimeout(again, 8000);
  try {
    await me.setLocalDescription(await me.createOffer());
    if (pc !== me) return;
    await me.setRemoteDescription({ type: 'answer', sdp: buildAnswer(me.localDescription.sdp) });
  } catch (e) { console.error(e); if (pc === me) again(); }
}

function again() {
  closePc();
  if (!stream) return;
  if (++retry > 4) { phase = 'lost'; draw(); return; }
  phase = 'connecting'; draw();
  timer = setTimeout(connect, 600 * retry);
}

async function keepAwake() {
  try { if (navigator.wakeLock && !document.hidden) lock = await navigator.wakeLock.request('screen'); } catch {}
}

async function start() {
  failText = '';
  if (!navigator.mediaDevices || !window.RTCPeerConnection) { failText = '請改用 Safari 開啟這個頁面。'; return draw(); }
  phase = 'asking'; draw();
  try { stream = await grab(); }
  catch (e) { phase = 'idle'; failText = micError(e); return draw(); }
  startMeter(); keepAwake();
  retry = 0;
  connect();
}

function stop() {
  send({ t: 'bye' });
  const s = stream; stream = null;
  closePc(); stopMeter();
  if (s) s.getTracks().forEach(t => t.stop());
  if (lock) lock.release().catch(() => {});
  lock = null; muted = false; phase = 'idle'; failText = '';
  draw();
}

$('mic').onclick = () => {
  if (phase === 'idle') return start();
  if (phase === 'lost') { retry = 0; return connect(); }
  if (phase === 'live') {
    muted = !muted;
    stream.getAudioTracks()[0].enabled = !muted;
    send({ t: 'mute', on: muted });
    draw();
  }
};
$('stop').onclick = stop;
$('nr').onchange = async () => {
  if (!stream) return;
  const old = stream;
  try {
    stream = null; old.getTracks().forEach(t => t.stop());   // iOS 同時只能有一個收音串流
    stream = await grab();
    if (pc) await pc.getSenders()[0].replaceTrack(stream.getAudioTracks()[0]);
    startMeter();
  } catch (e) { stop(); failText = micError(e); draw(); }
};
document.addEventListener('visibilitychange', () => {
  if (document.hidden || !stream) return;
  keepAwake();
  if (phase === 'lost') { retry = 0; connect(); }
});
window.addEventListener('hashchange', () => { if (phase !== 'idle') stop(); readLink(); draw(); });
window.addEventListener('pagehide', () => send({ t: 'bye' }));

readLink();
draw();
