// Splash screen (app start): once per app start, off switch + Preview in Settings → Appearance, never inside Home OS.
// Needs: uvicorn from the repo on :8797 (README §3), admin / Test-Passw0rd!x.
const { chromium } = require('playwright');
const OUT = process.argv[2]; const B = process.argv[3] || 'http://localhost:8797';
const sleep = ms => new Promise(r => setTimeout(r, ms));
let pass = 0, fail = 0;
const ok = (c, name, extra = '') => { c ? pass++ : fail++; console.log(`${c ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`); };
const has = (p) => p.evaluate(() => !!document.getElementById('ampSplash'));
(async () => {
  const b = await chromium.launch();
  const mk = async (theme) => {
    const ctx = await b.newContext({ locale: 'vi-VN', viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });
    await ctx.request.post(B + '/api/auth/login', { data: { username: 'admin', password: 'Test-Passw0rd!x' }, headers: { Origin: B } });
    if (theme) await ctx.addInitScript((t) => { if (!sessionStorage.getItem('amp_t')) { localStorage.setItem('amp_theme', t); sessionStorage.setItem('amp_t', 1); } }, theme);
    return ctx;
  };
  const ctx = await mk();
  const p = await ctx.newPage(); const errs = []; p.on('pageerror', e => errs.push(e.message));
  const t0 = Date.now();
  await p.goto(B + '/', { waitUntil: 'commit' });
  await p.waitForSelector('#ampSplash', { timeout: 5000 }).catch(() => {});
  ok(await has(p), 'S1 first open: splash shown');
  await sleep(Math.max(0, 900 - (Date.now() - t0))); await p.screenshot({ path: OUT + '/s1-splash-early.png' });
  await sleep(Math.max(0, 1900 - (Date.now() - t0))); await p.screenshot({ path: OUT + '/s2-splash-full.png' });
  await p.waitForFunction(() => !document.getElementById('ampSplash'), null, { timeout: 9000 }).catch(() => {});
  const gone = (Date.now() - t0) / 1000;
  ok(!(await has(p)) && gone >= 2.4 && gone < 6, 'S2 splash closes after the app loaded (min 2 s + exit)', gone.toFixed(1) + ' s');
  ok(await p.evaluate(() => Alpine.$data(document.body).apps.length >= 0 && document.querySelector('.page-layer').offsetHeight > 0), 'S3 app visible under it');
  await p.screenshot({ path: OUT + '/s3-after.png' });
  await p.reload(); await sleep(1200);
  ok(!(await has(p)), 'S4 reload in the same session: no splash');

  // Settings → Appearance: switch + Preview
  const D = (code) => p.evaluate((c) => { const d = Alpine.$data(document.body); return (new Function('d', c))(d); }, code);
  await D("d.lang = 'vi'; d.dataSetup.open = false; d.openSettings().then(() => { d.settingsModal.tab = 'appearance' })");
  await sleep(900);
  const sw = p.locator('[data-splash-toggle]');
  await sw.scrollIntoViewIfNeeded(); await sleep(400);
  ok(await sw.getAttribute('aria-checked') === 'true', 'S5 switch on by default');
  await p.screenshot({ path: OUT + '/s4-settings.png' });
  await p.locator('[data-splash-preview]').click(); await sleep(300);
  ok(await has(p), 'S6 Preview plays the splash over the page');
  await p.waitForFunction(() => !document.getElementById('ampSplash'), null, { timeout: 6000 }).catch(() => {});
  ok(!(await has(p)), 'S7 preview closes by itself');
  await sw.click(); await sleep(300);
  ok(await D('return d.uiChanges()') === 1, 'S8 switching off goes through the "N changes" bar');
  await D('return d.saveSettings()');
  const saved = await p.evaluate(() => JSON.parse(localStorage.getItem('amp_ui') || '{}').splash);
  ok(saved === false, 'S9 saved: amp_ui.splash = false', String(saved));
  // a new app start with the switch off -> no splash
  const st = await ctx.storageState();
  const ctx2 = await b.newContext({ storageState: st, viewport: { width: 390, height: 844 } });
  const p2 = await ctx2.newPage(); await p2.goto(B + '/'); await sleep(800);
  ok(!(await has(p2)), 'S10 switched off: no splash on a new app start');
  await ctx2.close();
  // inside Home OS -> never
  const ctx3 = await mk(); const p3 = await ctx3.newPage();
  await p3.goto(B + '/sw.js'); await p3.setContent(`<iframe src="${B}/?embed=homeos&theme=dark" style="width:390px;height:800px"></iframe>`);
  await sleep(2500);
  const fr = p3.frames().find(f => f !== p3.mainFrame());
  ok(fr && await fr.evaluate(() => !!document.querySelector('.page-layer') && !document.getElementById('ampSplash') && !document.documentElement.classList.contains('amp-splash')), 'S11 embedded in Home OS (frame): no splash');
  await ctx3.close();
  // light theme
  const ctx4 = await mk('light'); const p4 = await ctx4.newPage(); const t4 = Date.now();
  await p4.goto(B + '/', { waitUntil: 'commit' }); await p4.waitForSelector('#ampSplash', { timeout: 5000 }).catch(() => {});
  await sleep(Math.max(0, 1900 - (Date.now() - t4))); await p4.screenshot({ path: OUT + '/s5-splash-light.png' });
  ok(await has(p4), 'S12 light theme: splash shown');
  await ctx4.close();
  ok(errs.length === 0, 'S13 no page errors', errs.join(' | '));
  console.log(`SUMMARY ${pass} / ${pass + fail}`);
  await b.close();
})();
