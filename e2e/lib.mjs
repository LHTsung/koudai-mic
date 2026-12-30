import { createServer } from 'node:http';
import { readFileSync, writeFileSync, existsSync, rmSync, mkdirSync } from 'node:fs';
import { spawn, spawnSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { chromium } from 'playwright-core';

export const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
export const out = path.join(root, 'e2e', 'artifacts');
export const tmp = path.join(root, '.tools', 'e2e');
mkdirSync(out, { recursive: true });
rmSync(tmp, { recursive: true, force: true });
mkdirSync(tmp, { recursive: true });
export const sleep = ms => new Promise(r => setTimeout(r, ms));

/** 提供 docs/ 的本機伺服器，只綁 127.0.0.1。 */
export async function serve() {
  const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8' };
  const s = createServer((q, r) => {
    const name = new URL(q.url, 'http://x').pathname.replace(/^\/$/, '/index.html').slice(1);
    if (!['index.html', 'app.js'].includes(name)) { r.writeHead(404).end(); return; }
    r.writeHead(200, { 'content-type': types[path.extname(name)] }).end(readFileSync(path.join(root, 'docs', name)));
  });
  await new Promise(ok => s.listen(0, '127.0.0.1', ok));
  return { url: `http://localhost:${s.address().port}/`, close: () => s.close() };
}

export function buildHeadless() {
  const exe = path.join(root, '.tools', 'headless.exe');
  const r = spawnSync('pwsh', ['-NoProfile', '-Command',
    `. '${root}\\env.ps1'; Set-Location '${root}\\app'; go build -o '${exe}' ./cmd/headless; exit $LASTEXITCODE`], { stdio: 'inherit' });
  if (r.status !== 0) throw new Error('headless 建置失敗');
  return exe;
}

/** 440 Hz、峰值 -8 dBFS、48 kHz 單聲道，長度為整數個週期，循環播放沒有接縫。 */
export function toneWav(file, hz = 440, seconds = 10) {
  const n = 48000 * seconds, b = Buffer.alloc(44 + n * 2);
  b.write('RIFF', 0); b.writeUInt32LE(36 + n * 2, 4); b.write('WAVEfmt ', 8); b.writeUInt32LE(16, 16);
  b.writeUInt16LE(1, 20); b.writeUInt16LE(1, 22); b.writeUInt32LE(48000, 24); b.writeUInt32LE(96000, 28);
  b.writeUInt16LE(2, 32); b.writeUInt16LE(16, 34); b.write('data', 36); b.writeUInt32LE(n * 2, 40);
  for (let i = 0; i < n; i++) b.writeInt16LE(Math.round(13000 * Math.sin(2 * Math.PI * hz * i / 48000)), 44 + i * 2);
  writeFileSync(file, b);
}

/** 直接讀 44 bytes 之後的樣本；接收端被強制結束時檔頭不會更新，所以不看檔頭。 */
export function readWav(file) {
  const b = readFileSync(file).subarray(44);
  const p = new Float64Array(b.length >> 1);
  for (let i = 0; i < p.length; i++) p[i] = b.readInt16LE(i * 2) / 32768;
  return p;
}

export const rms = p => Math.sqrt(p.reduce((s, v) => s + v * v, 0) / Math.max(1, p.length));

/** 用 Goertzel 掃 100～2000 Hz 找主頻（1 Hz 一格），並回傳主頻能量占比。 */
export function dominant(p) {
  let best = 0, bestPower = 0;
  const seg = p.subarray(0, 48000);
  for (let f = 100; f <= 2000; f++) {
    const c = 2 * Math.cos(2 * Math.PI * f / 48000);
    let a = 0, b = 0;
    for (const v of seg) { const s = v + c * a - b; b = a; a = s; }
    const power = a * a + b * b - c * a * b;
    if (power > bestPower) { bestPower = power; best = f; }
  }
  return { hz: best, share: 2 * bestPower / seg.length ** 2 / rms(seg) ** 2 };
}

/** 超過 ms 毫秒的靜音段數。 */
export function gaps(p, ms) {
  let runs = 0, n = 0;
  for (const v of p) { if (Math.abs(v) < 0.002) { if (++n === ms * 48) runs++; } else n = 0; }
  return runs;
}

const running = new Set();
process.on('exit', () => { for (const p of running) p.kill(); });

/** 啟動接收端並等連結產生。--ip 127.0.0.1 讓它只綁 loopback，不會跳防火牆視窗。 */
export async function startReceiver(exe, page, name, extra = []) {
  const wav = path.join(tmp, `${name}.wav`), linkFile = path.join(tmp, `${name}.link`);
  rmSync(linkFile, { force: true });
  const args = ['--ip', '127.0.0.1', '--page', page, '--wav', wav, '--link-file', linkFile, ...extra];
  const p = spawn(exe, args, { stdio: ['ignore', 'pipe', 'pipe'] });
  running.add(p);
  let log = '';
  p.stdout.on('data', d => log += d);
  p.stderr.on('data', d => log += d);
  for (let i = 0; !existsSync(linkFile); i++) {
    if (i > 100 || p.exitCode !== null) throw new Error('接收端沒有啟動：' + log);
    await sleep(50);
  }
  await sleep(50);
  return {
    wav, link: readFileSync(linkFile, 'utf8'), log: () => log, samples: () => readWav(wav).length,
    async kill() { if (p.exitCode === null) { p.kill(); await new Promise(r => p.once('exit', r)); } running.delete(p); },
    exited: new Promise(r => p.once('exit', r)),
  };
}

export async function launch(tone) {
  const args = ['--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream',
    '--allow-loopback-in-peer-connection', '--autoplay-policy=no-user-gesture-required'];
  if (tone) args.push(`--use-file-for-fake-audio-capture=${tone}`);
  return chromium.launch({ channel: 'chrome', headless: true, args });
}
