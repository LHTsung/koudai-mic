// 端對端測試：真的 Chrome 開 docs/ 手機頁，連到真的接收端，檢查寫出來的聲音。
import path from 'node:path';
import assert from 'node:assert/strict';
import { buildHeadless, dominant, gaps, launch, readWav, rms, serve, sleep, startReceiver, tmp, toneWav } from './lib.mjs';

const exe = process.env.KOUDAI_EXE || buildHeadless();
const prefix = process.env.KOUDAI_EXE ? ['--headless', '--data-dir', path.join(tmp, 'cfg')] : ['--config', path.join(tmp, 'config.json')];
const tone = path.join(tmp, 'tone.wav');
toneWav(tone);
const web = await serve();
const browser = await launch(tone);
const results = [];
const step = async (name, f) => {
  const t = Date.now();
  try { const d = await f(); results.push(true); console.log(`✔ ${name}（${((Date.now() - t) / 1000).toFixed(1)} 秒）${d ? '\n    ' + d : ''}`); }
  catch (e) { results.push(false); console.log(`✘ ${name}\n    ${e.message}`); }
};
const title = (page, text, timeout = 15000) =>
  page.waitForFunction(t => document.getElementById('title').textContent === t, text, { timeout });
const open = async link => {
  const page = await (await browser.newContext({ viewport: { width: 390, height: 844 } })).newPage();
  page.on('pageerror', e => console.log('    頁面錯誤：' + e.message));
  await page.goto(link);
  await page.uncheck('#nr'); // 降噪會把固定的單音當成噪音消掉
  return page;
};
const start = page => page.click('#mic');
const live = '電腦正在收音';

try {
  let rx = await startReceiver(exe, web.url, 'a', prefix);
  const a = await open(rx.link);
  let from, page2;

  await step('按「開始」後變成「電腦正在收音」', async () => {
    const t = Date.now();
    await start(a);
    await title(a, live);
    return `連線花了 ${Date.now() - t} 毫秒`;
  });

  await step('收到的主頻是 440 Hz，沒有斷音', async () => {
    await sleep(2000);
    from = rx.samples();
    await sleep(20000);
    const p = readWav(rx.wav).subarray(from);
    const d = dominant(p), g = gaps(p, 5);
    let clicks = 0;
    const limit = 2 * Math.PI * 440 / 48000 * rms(p) * Math.SQRT2 * 2;
    for (let i = 1; i < p.length; i++) if (Math.abs(p[i] - p[i - 1]) > limit) clicks++;
    const info = `${(p.length / 48000).toFixed(1)} 秒，主頻 ${d.hz} Hz（占 ${(d.share * 100).toFixed(1)}%），RMS ${rms(p).toFixed(3)}，超過 5 毫秒的斷音 ${g} 次，爆音 ${clicks} 次`;
    assert(Math.abs(d.hz - 440) <= 1 && d.share > .9 && rms(p) > .05 && g === 0 && clicks === 0, info);
    return info;
  });

  await step('靜音與取消靜音', async () => {
    await a.click('#mic');
    await title(a, '已靜音');
    await sleep(500);
    from = rx.samples();
    await sleep(1500);
    const muted = rms(readWav(rx.wav).subarray(from));
    assert(rx.log().includes('muted=true'), '接收端沒有收到靜音');
    await a.click('#mic');
    await title(a, live);
    await sleep(500);
    from = rx.samples();
    await sleep(1500);
    const back = rms(readWav(rx.wav).subarray(from));
    const info = `靜音時 RMS ${muted.toFixed(5)}，恢復後 ${back.toFixed(3)}`;
    assert(muted < 1e-4 && back > .05, info);
    return info;
  });

  await step('電腦端被強制結束再重開，手機自動重連', async () => {
    const link = rx.link;
    await rx.kill();
    await a.waitForFunction(t => document.getElementById('title').textContent !== t, live, { timeout: 20000 });
    rx = await startReceiver(exe, web.url, 'b', prefix);
    assert.equal(rx.link, link, '重開後連結改變了');
    const t = Date.now();
    await title(a, live, 40000);
    await sleep(1500);
    from = rx.samples();
    await sleep(2000);
    const p = readWav(rx.wav).subarray(from);
    assert(Math.abs(dominant(p).hz - 440) <= 1 && gaps(p, 5) === 0, '重連後聲音不正常');
    return `電腦端重開後 ${((Date.now() - t - 3500) / 1000).toFixed(1)} 秒恢復收音`;
  });

  await step('第二支手機取代第一支', async () => {
    page2 = await open(rx.link);
    await start(page2);
    await title(page2, live);
    await title(a, '已改用另一支手機。');
    await sleep(6000);
    assert.equal(await page2.textContent('#title'), live, '第二支手機沒有維持連線');
    assert.equal(await a.textContent('#title'), '已改用另一支手機。', '第一支手機不該自己搶回去');
  });

  await step('按「停止」後電腦端離線', async () => {
    const t = Date.now();
    await page2.click('#stop');
    await title(page2, '用這支手機當麥克風');
    for (let i = 0; !rx.log().trimEnd().includes('connected=false', rx.log().lastIndexOf('connected=true')); i++) {
      assert(i < 80, '電腦端 8 秒內沒有離線');
      await sleep(100);
    }
    return `${Date.now() - t} 毫秒內離線`;
  });

  await step('錯誤的密碼連不上', async () => {
    const parts = rx.link.split('.');
    const i = rx.link.indexOf('#1.');
    const h = rx.link.slice(i + 1).split('.');
    h[2] = h[2].split('').reverse().join('');
    const before = rx.log();
    const p = await open(rx.link.slice(0, i + 1) + h.join('.'));
    await start(p);
    await sleep(6000);
    assert.notEqual(await p.textContent('#title'), live);
    assert.equal(rx.log(), before, '電腦端不該有任何連線事件');
    await p.context().close();
    void parts;
  });

  await rx.kill();
} finally {
  await browser.close();
  web.close();
}
console.log(`${results.filter(Boolean).length}/${results.length} 通過`);
process.exit(results.every(Boolean) ? 0 : 1);
