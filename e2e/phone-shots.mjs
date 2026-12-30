// 手機頁各狀態的截圖（390x844，淺色與深色），順便把電腦視窗截圖裡的 QR code 解出來。
import path from 'node:path';
import { existsSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { buildHeadless, launch, out, serve, sleep, startReceiver, tmp, toneWav } from './lib.mjs';
import jsQR from 'jsqr';
import { PNG } from 'pngjs';

const pc = path.join(out, 'pc-waiting.png');
if (existsSync(pc)) {
  const img = PNG.sync.read(await readFile(pc));
  const code = jsQR(new Uint8ClampedArray(img.data), img.width, img.height);
  console.log(code ? `QR code 可解出：${code.data.slice(0, 48)}…（第 ${code.version} 版）` : '✘ 截圖裡的 QR code 解不出來');
  if (!code) process.exitCode = 1;
}

const exe = buildHeadless(), tone = path.join(tmp, 'tone.wav');
toneWav(tone);
const web = await serve(), browser = await launch(tone);
const cfg = ['--config', path.join(tmp, 'shots.json')];
let rx = await startReceiver(exe, web.url, 'shots', cfg);
const shot = async (page, name) => {
  const overflow = await page.evaluate(() => [document.documentElement.scrollWidth - innerWidth, document.documentElement.scrollHeight - innerHeight]);
  // 圓鈕上的字要落在圓內：量文字外框四角到圓心的距離。
  const label = await page.evaluate(() => {
    const mic = document.getElementById('mic');
    if (mic.hidden) return null;
    const c = mic.getBoundingClientRect(), r = document.createRange();
    r.selectNodeContents(mic);
    const b = r.getBoundingClientRect(), x = c.x + c.width / 2, y = c.y + c.height / 2;
    const reach = Math.max(...[b.left, b.right].flatMap(i => [b.top, b.bottom].map(j => Math.hypot(i - x, j - y))));
    return { text: mic.textContent, size: getComputedStyle(mic).fontSize, lines: r.getClientRects().length, reach: Math.round(reach), radius: c.width / 2 };
  });
  if (label) {
    const ok = label.reach < label.radius - 8 && label.lines === 1;
    console.log(`  圓鈕「${label.text}」${label.size}，${label.lines} 行，最遠 ${label.reach} / 半徑 ${label.radius} ${ok ? '在圓內' : '✘ 超出圓鈕'}`);
    if (!ok) process.exitCode = 1;
  }
  await page.screenshot({ path: path.join(out, name) });
  console.log(name, overflow[0] > 0 || overflow[1] > 0 ? `✘ 超出畫面 ${overflow}` : '沒有超出畫面');
};
const title = (p, t, timeout = 60000) => p.waitForFunction(x => document.getElementById('title').textContent === x, t, { timeout });
const pages = [];
for (const scheme of ['light', 'dark']) {
  const ctx = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, colorScheme: scheme, isMobile: true, hasTouch: true });
  const blank = await ctx.newPage();
  await blank.goto(web.url);
  await shot(blank, `phone-${scheme}-0-no-link.png`);
  await blank.close();
  // 卡在權限詢問與連線中的畫面：讓 getUserMedia 或連線不要完成。
  for (const [name, text, script] of [
    ['asking', '請允許使用麥克風', () => { navigator.mediaDevices.getUserMedia = () => new Promise(() => {}); }],
    ['connecting', null, () => { RTCPeerConnection.prototype.setRemoteDescription = () => new Promise(() => {}); }],
  ]) {
    const w = await ctx.newPage();
    await w.addInitScript(script);
    await w.goto(rx.link);
    await w.click('#mic');
    if (text) await title(w, text); else await w.waitForFunction(() => document.getElementById('mic').textContent === '連線中');
    await shot(w, `phone-${scheme}-5-${name}.png`);
    await w.close();
  }
  const p = await ctx.newPage();
  await p.goto(rx.link);
  await shot(p, `phone-${scheme}-1-idle.png`);
  await p.uncheck('#nr');
  await p.click('#mic');
  await title(p, '電腦正在收音');
  await sleep(500);
  await shot(p, `phone-${scheme}-2-live.png`);
  await p.click('#mic');
  await title(p, '已靜音');
  await sleep(200);
  await shot(p, `phone-${scheme}-3-muted.png`);
  await p.click('#mic');
  pages.push([scheme, p]);
  if (scheme === 'light') { await p.click('#stop'); await sleep(500); await p.click('#mic'); }
}
const last = pages[1][1], first = pages[0][1];
await first.waitForTimeout(1500);
await rx.kill();
// 第一支手機已被取代，重新按開始讓它也走到「連不到電腦」。
if (await first.textContent('#mic') === '開始') await first.click('#mic');
for (const [scheme, p] of [['light', first], ['dark', last]]) {
  await title(p, '連不到電腦', 90000);
  await shot(p, `phone-${scheme}-4-lost.png`);
}
await browser.close();
web.close();
process.exit();
