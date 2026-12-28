// Diagnostics (About) + "Check a backup file" + 30-day reminder (Settings → Configuration backup), iPhone size.
// Needs AppManager on the given address with admin / Test-Passw0rd!x and no full export yet; SEALED=1 when its secrets are
// encrypted (Go): then the reminder must show. Run: node e2e33.js <shots dir> <url>
const { chromium } = require('playwright');
const fs = require('fs');
const OUT = process.argv[2]; const B = process.argv[3] || 'http://localhost:8797';
const SEALED = process.env.SEALED === '1';
const sleep = ms => new Promise(r => setTimeout(r, ms));
let pass = 0, fail = 0;
const ok = (c, name, extra = '') => { c ? pass++ : fail++; console.log(`${c ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`); };
(async () => {
  const b = await chromium.launch();
  const ctx = await b.newContext({ locale: 'vi-VN', viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true, acceptDownloads: true });
  await ctx.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: B });
  await ctx.request.post(B + '/api/auth/login', { data: { username: 'admin', password: 'Test-Passw0rd!x' }, headers: { Origin: B } });
  await ctx.addInitScript(() => sessionStorage.setItem('amp_sp', '1'));
  const p = await ctx.newPage(); const errs = []; p.on('pageerror', e => errs.push(e.message));
  await p.goto(B + '/'); await sleep(2500);
  const D = (code) => p.evaluate((c) => (new Function('d', c))(Alpine.$data(document.body)), code);
  await D("d.lang = 'vi'; d.dataSetup.open = false; return d.openSettings()"); await sleep(1500);
  const short = 'Hơn 30 ngày chưa sao lưu đủ';
  ok(await p.getByText(short).isVisible() === SEALED, `U1 reminder on the settings list only when secrets are encrypted (${SEALED})`);

  await D("d.openSettingsSection('about')"); await sleep(900);
  const box = p.locator('[data-diagnostics]'); await box.scrollIntoViewIfNeeded();
  await box.locator('button').click(); await sleep(900);
  const shown = await box.locator('pre').innerText();
  ok(shown.startsWith('AppManager Pro diagnostics'), 'U2 text is shown before it is copied');
  await box.locator('button').click(); await sleep(300);
  ok((await p.evaluate(() => navigator.clipboard.readText())).trim() === shown.trim(), 'U3 second tap copies exactly that text');
  await sleep(2500); await box.scrollIntoViewIfNeeded(); await p.screenshot({ path: `${OUT}/diagnostics.png` });

  await D("d.openSettingsSection('config')"); await sleep(1000);
  const rem = p.locator('[data-cfg-remind]');
  ok(await rem.isVisible() === SEALED, 'U4 reminder on the backup page');
  if (SEALED) await p.screenshot({ path: `${OUT}/reminder.png` });
  const [dl] = await Promise.all([p.waitForEvent('download'), D("const e = d.cfgState.exp; e.pw = e.pw2 = 'Backup-Pass-2026'; d.exportConfig()")]);
  const file = `${OUT}/x.ampbak`; await dl.saveAs(file); await sleep(500);
  ok(!(await rem.isVisible()), 'U5 a full export clears the reminder');

  const ver = p.locator('[data-cfg-verify]');
  const tryFile = async (path, pw) => {
    await ver.locator('input[type=file]').setInputFiles(path); await sleep(300);
    await ver.locator('input[type=password]').fill(pw); await ver.locator('button').click();
    await p.waitForFunction(() => !Alpine.$data(document.body).cfgState.ver.busy, null, { timeout: 30000 }); await sleep(300);
  };
  await tryFile(file, 'wrong-password');
  ok(await ver.locator('.text-rose-300').isVisible() && !(await ver.locator('[data-cfg-verified]').count()), 'U6 wrong password: error, no summary');
  await tryFile(file, 'Backup-Pass-2026');
  const res = await ver.locator('[data-cfg-verified]').innerText();
  ok(/Ngày xuất/.test(res) && /Quản trị đang hoạt động\s+Có/.test(res) && /Số bí mật đã lưu\s+\d/.test(res), 'U7 summary shown', res.replace(/\s+/g, ' '));
  ok(await D("return !d.cfgState.ver.pw && !d.cfgState.ver.text && !d.cfgState.imp.info"), 'U8 password and file dropped, restore part untouched');
  await sleep(2500); await ver.scrollIntoViewIfNeeded(); await p.screenshot({ path: `${OUT}/verify.png` });
  for (const l of ['en', 'de', 'es', 'fr', 'ja', 'zh']) {
    await D(`return d.ensureLang ? Promise.resolve(d.ensureLang('${l}')).then(() => { d.lang = '${l}'; }) : (d.lang = '${l}')`); await sleep(500);
    const w = await p.evaluate(() => document.documentElement.scrollWidth); const txt = await ver.innerText();
    ok(w <= 390 && !/cfg[A-Z]/.test(txt), `U9 ${l}: translated, no sideways scroll`);
  }
  fs.unlinkSync(file);
  ok(!errs.length, 'U10 no JavaScript error', errs.join('; '));
  await b.close();
  console.log(`SUMMARY ${pass} / ${pass + fail}`); process.exit(fail ? 1 : 0);
})();
