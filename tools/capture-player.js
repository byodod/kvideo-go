// Capture the player with danmaku + duration/ad badges.
const { spawn } = require('child_process');
const fs = require('fs');
const path = require('path');

const OUT = 'D:\\DockerProject\\TV\\kvideo-go\\shots';
const CHROME = 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe';
const PORT = 9477;
const BASE = `http://127.0.0.1:${PORT}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const url = 'http://127.0.0.1:3933/play?id=1001&source=mock&episode=1&title=' + encodeURIComponent('测试电影 · 第02集');

(async () => {
  const chrome = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check',
    '--hide-scrollbars', '--window-size=1440,1000',
    '--autoplay-policy=no-user-gesture-required',
    `--remote-debugging-port=${PORT}`,
    `--user-data-dir=${path.join(OUT, '..', '.chrome-player')}`,
    'about:blank',
  ], { stdio: 'ignore' });

  const wait = async (fn, timeout = 30000) => {
    const t0 = Date.now();
    while (Date.now() - t0 < timeout) {
      try { if (await fn()) return true; } catch {}
      await sleep(200);
    }
    throw new Error('timeout');
  };

  try {
    await wait(async () => (await fetch(`${BASE}/json/version`)).ok);
    const target = await (await fetch(`${BASE}/json/new?about:blank`, { method: 'PUT' })).json();
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

    let id = 0;
    const pending = new Map();
    ws.onmessage = (ev) => {
      const m = JSON.parse(ev.data);
      if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
    };
    const send = (method, params = {}) => new Promise((resolve, reject) => {
      const msgId = ++id;
      pending.set(msgId, (m) => (m.error ? reject(new Error(JSON.stringify(m.error))) : resolve(m.result)));
      ws.send(JSON.stringify({ id: msgId, method, params }));
    });
    const evalJS = async (expression) => {
      const r = await send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
      return r.result ? r.result.value : undefined;
    };

    await send('Page.enable');
    await send('Runtime.enable');
    await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });
    await send('Page.navigate', { url });

    await sleep(9000);
    const info = await evalJS(`(() => {
      const v = document.querySelector('#video');
      const c = document.querySelector('#danmakuCanvas');
      return {
        t: v ? v.currentTime : -1,
        paused: v ? v.paused : null,
        dur: v ? v.duration : null,
        canvas: c ? [c.width, c.height] : null,
        toggle: (document.querySelector('#danmakuToggle') || {}).textContent || '',
        statDur: (document.querySelector('#statDur') || {}).textContent || '',
        statAds: (document.querySelector('#statAds') || {}).textContent || '',
        badges: (document.querySelector('#playerBadges') || {}).textContent || '',
      };
    })()`);
    console.log(JSON.stringify(info));

    const shot = await send('Page.captureScreenshot', { format: 'png' });
    fs.writeFileSync(path.join(OUT, 'player-danmaku.png'), Buffer.from(shot.data, 'base64'));
    console.log('captured player-danmaku.png');
    ws.close();
  } finally {
    try { chrome.kill(); } catch {}
  }
  process.exit(0);
})().catch((e) => { console.error('ERR', e.message); process.exit(1); });
