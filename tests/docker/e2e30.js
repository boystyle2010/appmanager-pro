// 0.30: compose editor — colours, line numbers, live checks, "Change to …" fixes, Docker errors on their line.
// Needs: uvicorn from the repo on :8797 (README §3) and a compose app "demo-web" (nginx) under $S/AppData.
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
  await D("return d.switchEditTab('yaml')"); await sleep(1500);
  const ed = '[data-yaml-editor="editModal"]';
  ok(await p.locator(ed + ' .y-key').count() > 5, 'E1 YAML keys are coloured');
  ok(await p.locator(ed + ' .cl-n').count() >= 12, 'E2 every line has a number');
  ok(await p.locator('[data-lint="editModal"]').innerText().then(t => t.includes('Không thấy lỗi')), 'E3 clean file: "no problems"');
  await p.screenshot({ path: OUT + '/y1-editor-clean.png' });

  // typing mistakes like the owner's: pulished, a wrong restart value, a bad port
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('published:', 'pulished:').replace('unless-stopped', 'unles-stopped').replace('target: 80', 'target: 99999')`);
  await sleep(1500);
  const probs = await D('return d.yamlLint.editModal.map(p => [p.line, p.code, p.params.fix || ""])');
  console.log('   problems', JSON.stringify(probs));
  ok(probs.some(x => x[1] === 'unknown_key_fix' && x[2] === 'published'), 'E4 "pulished" -> suggests "published"');
  ok(probs.some(x => x[1] === 'bad_value_fix' && x[2] === 'unless-stopped'), 'E5 restart typo -> "unless-stopped"');
  ok(probs.some(x => x[1] === 'bad_port'), 'E6 port 99999 is marked');
  ok(await p.locator(ed + ' .cl-err .y-err').count() >= 3, 'E7 wavy underline on the wrong words, red line numbers');
  await p.screenshot({ path: OUT + '/y2-editor-errors.png' });

  // the text layer and the coloured layer line up (same height with wrapping)
  await D(`d.editModal.rawYaml += '    labels:\\n      very.long.label.to.wrap.on.a.phone: "' + 'x'.repeat(140) + '"\\n'`); await sleep(1200);
  const h = await p.evaluate((s) => { const r = document.querySelector(s); const ta = r.querySelector('textarea'), pre = r.querySelector('pre'); return [ta.scrollHeight, pre.offsetHeight, ta.clientWidth, pre.clientWidth]; }, ed);
  ok(Math.abs(h[0] - h[1]) <= 2 && h[2] === h[3], 'E8 textarea and colours wrap the same way', JSON.stringify(h));

  // tap a problem -> scroll + select the word; then "Fix all"
  await p.locator('[data-lint="editModal"] button').filter({ hasText: 'Dòng' }).first().click(); await sleep(600);
  const sel = await p.evaluate((s) => { const ta = document.querySelector(s + ' textarea'); return ta.value.slice(ta.selectionStart, ta.selectionEnd); }, ed);
  ok(['pulished', 'unles-stopped', '99999'].includes(sel), 'E9 tapping a problem selects the word', sel);
  await p.locator('[data-lint="editModal"] button').filter({ hasText: 'Sửa tất cả' }).click(); await sleep(1500);
  const y = await D('return d.editModal.rawYaml');
  ok(y.includes('published: "8881"') && y.includes('unless-stopped'), 'E10 "Fix all" corrected the typos');
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('target: 99999', 'target: 80')`); await sleep(1500);
  ok(await D('return d.yamlLint.editModal.length') === 0, 'E11 no problems after fixing');

  // a mistake only Docker knows about -> its error lands on the right line
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('    environment:', '    pids_limit: lots\\n    environment:')`); await sleep(1200);
  await D('return d.validateCompose()'); await sleep(3000);
  const dock = await D('return d.yamlLint.editModal.map(p => [p.line, p.code])');
  const line = await D("return d.editModal.rawYaml.split('\\n').findIndex(l => l.includes('pids_limit')) + 1");
  ok(dock.some(x => x[1] === 'compose' && x[0] === line), 'E12 docker compose error marked on its line', JSON.stringify(dock) + ' line ' + line);
  await p.screenshot({ path: OUT + '/y3-docker-error.png' });

  // real typing: Enter keeps the indentation, one level deeper after "key:"
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('    pids_limit: lots\\n', '')`); await sleep(300);
  const ta = p.locator(ed + ' textarea');
  await ta.click(); await p.keyboard.press('ControlOrMeta+End');
  await ta.evaluate((el) => { const i = el.value.indexOf('\n    environment:'); el.setSelectionRange(i, i); });
  await p.keyboard.press('Enter'); await p.keyboard.type('healthcheck:'); await p.keyboard.press('Enter'); await p.keyboard.type('test: ["CMD", "true"]');
  await sleep(1200);
  const typed = await D('return d.editModal.rawYaml');
  console.log('   typed', JSON.stringify(typed.slice(typed.indexOf('restart'), typed.indexOf('restart') + 160)));
  // caret was after "protocol: tcp" (8 spaces): Enter keeps 8, then "healthcheck:" + Enter goes 2 deeper
  ok(typed.includes('protocol: tcp\n        healthcheck:\n          test: ["CMD", "true"]\n'), 'E13 Enter auto-indents');
  ok(await D("return d.yamlLint.editModal.some(p => p.code === 'unknown_key' && p.params.key === 'healthcheck')"),
     'E14 healthcheck typed inside ports is flagged');
  await p.screenshot({ path: OUT + '/y4-typed.png' });

  // YAML syntax error (bad indentation) + tab
  await D("d.editModal.rawYaml = d.editModal.rawYaml.split(String.fromCharCode(10)).filter(l => !/^ {8}healthcheck:|^ {10}test: /.test(l)).join(String.fromCharCode(10))"); await sleep(1500);
  ok(await D('return d.yamlLint.editModal.length') === 0, 'E14b clean again');
  await D(`d.editModal.rawYaml = d.editModal.rawYaml.replace('    restart:', '   restart:')`); await sleep(1500);
  const syn = await D('return d.yamlLint.editModal.map(p => p.code)');
  ok(syn.some(c => c.startsWith('yaml')), 'E15 YAML indentation error is shown', JSON.stringify(syn));
  await p.screenshot({ path: OUT + '/y5-yaml-syntax.png' });
  await D('d.closeEditModal ? d.closeEditModal() : (d.editModal.open = false)'); await sleep(600);

  // deploy window uses the same editor
  await D('d.openDeployModal()'); await sleep(600); await D('d.loadSampleCompose()'); await sleep(1500);
  ok(await p.locator('[data-yaml-editor="deployModal"] .y-key').count() > 5, 'E16 deploy window: coloured editor');
  await D(`d.deployModal.rawYaml = d.deployModal.rawYaml.replace('image: nginx:alpine', 'imgae: nginx:alpine')`); await sleep(1500);
  const dp = await D('return d.yamlLint.deployModal.map(p => [p.code, p.params.fix || ""])');
  ok(dp.some(x => x[1] === 'image'), 'E17 deploy window: "imgae" -> "image"', JSON.stringify(dp));
  await p.screenshot({ path: OUT + '/y6-deploy.png' });

  ok(errs.length === 0, 'E18 no page errors', errs.join(' | '));
  console.log(`SUMMARY ${pass}/${pass + fail}`);
  await b.close();
})();
