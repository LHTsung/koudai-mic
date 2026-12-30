// 完整聲音路徑：Chrome 手機頁 → WebRTC → WASAPI 播進 VB-CABLE → 從 CABLE Output 錄回來。
// 需要已安裝 VB-CABLE。不改預設裝置，音量只用一成，喇叭不會發出聲音。
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import assert from 'node:assert/strict';
import { dominant, gaps, launch, readWav, rms, root, serve, sleep, startReceiver, tmp, toneWav } from './lib.mjs';

const [exe, check, output = 'CABLE In'] = process.argv.slice(2);
const tone = path.join(tmp, 'tone.wav'), rec = path.join(tmp, 'cable.wav');
toneWav(tone);
const web = await serve(), browser = await launch(tone);
try {
  const rx = await startReceiver(exe, web.url, 'cable', ['--config', path.join(tmp, 'cable.json'), '--output', output, '--volume', '0.1', '--duration', '25s']);
  const page = await browser.newPage();
  await page.goto(rx.link);
  await page.uncheck('#nr');
  await page.click('#mic');
  await page.waitForFunction(() => document.getElementById('title').textContent === '電腦正在收音');
  await sleep(2000);
  const r = spawnSync(check, ['--record', rec, '--duration', '10s'], { encoding: 'utf8' });
  assert.equal(r.status, 0, r.stderr);
  const rate = Number(/rate=(\d+)/.exec(r.stdout)[1]);
  const p = readWav(rec).subarray(rate / 2);
  const d = dominant(p);
  console.log(r.stdout.trim());
  console.log(`主頻 ${(d.hz * rate / 48000).toFixed(1)} Hz（占 ${(d.share * 100).toFixed(1)}%），RMS ${rms(p).toFixed(4)}，5 毫秒以上斷音 ${gaps(p, 5)} 次`);
  await rx.exited;
  console.log(rx.log().trim());
  assert(Math.abs(d.hz * rate / 48000 - 440) < 2 && d.share > .9 && gaps(p, 5) === 0);
  console.log('通過');
} finally { await browser.close(); web.close(); }
void root;
process.exit(0);
