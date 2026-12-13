// Compose "Save & Apply": progress on the button, background-watch banner, late crash -> previous compose restored.
// Needs: uvicorn from the repo on :8797 (README §3) and a compose app "demo-web" (nginx, env TZ) under its APPDATA_DIR.
const { chromium } = require('playwright');
const OUT = process.argv[2]; const B = process.argv[3] || 'http://localhost:8797';
const sleep = ms => new Promise(r => setTimeout(r, ms));
let pass = 0, fail = 0;
const ok = (c, name, extra = '') => { c ? pass++ : fail++; console.log(`${c ? 'PASS' : 'FAIL'} ${name}${extra ? ' — ' + extra : ''}`); };
(async () => {
  const b = await chromium.launch();
  const ctx = await b.newContext({ locale: 'vi-VN', viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });
  await ctx.request.post(B + '/api/auth/login', { data: { username: 'admin', password: 'Test-Passw0rd!x' }, headers: { Origin: B } });
  const p = await ctx.newPage(); const errs = []; p.on('pageerror', e => errs.push(e.message));
  const D = (code) => p.evaluate((c) => { const d = Alpine.$data(document.body); return (new Function('d', c))(d); }, code);
  await p.goto(B + '/'); await sleep(2000); await D("d.lang = 'vi'; d.dataSetup.open = false");
  await D('return d.loadApps()'); await sleep(800);
  await D("return d.openEditModal(d.apps.find(a => a.name === 'demo-web'))"); await sleep(1500);
  await D("return d.switchEditTab('yaml')"); await sleep(1200);

  // 1) a real change -> button shows "Checking the app… n/10 s"
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace(/TZ: .*/, 'TZ: ' + (d.editModal.rawYaml.includes('Asia/Bangkok') ? 'Asia/Ho_Chi_Minh' : 'Asia/Bangkok'))`); await sleep(600);
  const t0 = Date.now();
  await D('d.applyCompose(); return 1');
  let btn = '';
  for (let i = 0; i < 20; i++) {
    await sleep(500);
    btn = await D('return d.editModal.saving ? d.applyProgressText() : ""');
    if (/\d+\/10 giây/.test(btn) && /^Đang kiểm tra app… [4-9]/.test(btn)) break;
  }
  ok(/Đang kiểm tra app… \d+\/10 giây/.test(btn), 'C1 button shows the check progress', btn);
  await p.screenshot({ path: OUT + '/c1-checking.png' });
  for (let i = 0; i < 40 && await D('return d.editModal.saving'); i++) await sleep(500);
  const dt = (Date.now() - t0) / 1000;
  ok(dt < 16, 'C2 saved after the quick check (not 25 s)', dt.toFixed(1) + ' s');
  await sleep(800);
  const banner = await p.locator('[data-compose-watch]').innerText().catch(() => '');
  ok(/Vẫn đang theo dõi app thêm \d+ giây/.test(banner) && await p.locator('[data-compose-watch]').isVisible(), 'C3 background-watch banner visible', banner);
  await p.screenshot({ path: OUT + '/c2-watching.png' });

  // 2) a change that crashes after 15 s -> saved, then restored by the background watch
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('    restart: unless-stopped', '    restart: unless-stopped\\n    command: ["sh", "-c", "sleep 15; exit 3"]')`); await sleep(600);
  await D('return d.applyCompose()');
  ok(await D('return d.editModal.feedbackOk'), 'C4 late-crashing change is first reported as saved');
  let fb = '';
  for (let i = 0; i < 90; i++) {
    await sleep(1000);
    fb = await D('return d.editModal.feedbackOk ? "" : d.editModal.feedback');
    if (fb) break;
  }
  ok(fb.includes('Đã trả lại docker-compose.yml cũ'), 'C5 crash found in the background: previous compose restored', fb);
  ok(!(await D('return d.editModal.rawYaml')).includes('exit 3'), 'C6 editor reloaded with the restored compose');
  await sleep(500);
  await p.screenshot({ path: OUT + '/c3-rolled-back.png' });
  ok(errs.length === 0, 'C7 no page errors', errs.join(' | '));
  console.log(`SUMMARY ${pass} / ${pass + fail}`);
  await b.close();
})();
