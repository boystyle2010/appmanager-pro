/* AppManager Pro — YAML editor: syntax colours, line numbers and lint markers (no library).
   The highlighted <pre> sits under a transparent <textarea> with the same font, padding and wrapping,
   so every line keeps its number even when it wraps on a phone. */
(function () {
  const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const BOOL = /^(true|false|yes|no|on|off|null|~)$/i;
  const NUM = /^[-+]?(\d[\d_]*(\.\d+)?([eE][-+]?\d+)?|0x[0-9a-fA-F]+|0o[0-7]+|\.inf|\.nan)$/;

  // index of " #" (comment) outside quotes, or -1
  function commentAt(s, from) {
    let q = '';
    for (let i = from; i < s.length; i++) {
      const c = s[i];
      if (q) { if (c === q && (q === "'" || s[i - 1] !== '\\')) q = ''; continue; }
      if ((c === '"' || c === "'") && (i === from || /[\s:\[{,]/.test(s[i - 1]))) { q = c; continue; }
      if (c === '#' && (i === 0 || /\s/.test(s[i - 1]))) return i;
    }
    return -1;
  }

  // a plain or quoted value -> segments, with ${VAR} picked out
  function valueSegs(v) {
    if (!v) return [];
    const t = v.trim();
    let cls = 'y-plain';
    if (/^["']/.test(t)) cls = 'y-str';
    else if (/^[&*][^\s]+/.test(t)) cls = 'y-anchor';
    else if (/^!/.test(t)) cls = 'y-anchor';
    else if (BOOL.test(t)) cls = 'y-bool';
    else if (NUM.test(t)) cls = 'y-num';
    else if (/^[\[{]/.test(t)) cls = 'y-flow';
    const out = [];
    const re = /\$\{[^}]*\}|\$[A-Za-z_][A-Za-z0-9_]*/g;
    let last = 0; let m;
    while ((m = re.exec(v))) {
      if (m.index > last) out.push([v.slice(last, m.index), cls]);
      out.push([m[0], 'y-var']);
      last = m.index + m[0].length;
    }
    if (last < v.length) out.push([v.slice(last), cls]);
    return out;
  }

  function tokenize(lines) {
    const res = [];
    let block = -1; // indent of the line that opened a | or > block
    for (const s of lines) {
      const ind = s.match(/^\s*/)[0].length;
      if (block >= 0) {
        if (!s.trim() || ind > block) { res.push([[s, 'y-str']]); continue; }
        block = -1;
      }
      const segs = [];
      let i = ind;
      if (ind) segs.push([s.slice(0, ind), '']);
      const rest = s.slice(ind);
      if (rest.startsWith('#')) { segs.push([rest, 'y-cmt']); res.push(segs); continue; }
      if (/^(---|\.\.\.)(\s|$)/.test(rest)) { segs.push([rest, 'y-doc']); res.push(segs); continue; }
      let keyIndent = ind;
      let m;
      while ((m = s.slice(i).match(/^-(\s+|$)/))) {
        segs.push(['-', 'y-dash']);
        if (m[1]) segs.push([m[1], '']);
        i += m[0].length;
        keyIndent = i;
      }
      const cm = commentAt(s, i);
      const body = cm >= 0 ? s.slice(i, cm) : s.slice(i);
      const tail = cm >= 0 ? s.slice(cm) : '';
      const km = body.match(/^("(?:[^"\\]|\\.)*"|'[^']*'|[^\s#'"\[{][^#]*?)(\s*:)(?=\s|$)/);
      let val = body;
      if (km) {
        segs.push([km[1], 'y-key'], [km[2], 'y-punct']);
        val = body.slice(km[0].length);
      }
      const lead = val.match(/^\s*/)[0];
      if (lead) segs.push([lead, '']);
      const v = val.slice(lead.length);
      if (/^[|>][-+0-9]*\s*$/.test(v)) { segs.push([v, 'y-punct']); block = keyIndent; }
      else segs.push(...valueSegs(v));
      if (tail) segs.push([tail, 'y-cmt']);
      res.push(segs);
    }
    return res;
  }

  // split segments so the [from, to) columns (0-based) get an extra class
  function mark(segs, from, to, cls) {
    const out = [];
    let pos = 0;
    for (const [text, c] of segs) {
      const a = pos; const b = pos + text.length;
      pos = b;
      if (b <= from || a >= to) { out.push([text, c]); continue; }
      const x = Math.max(from, a) - a; const y = Math.min(to, b) - a;
      if (x > 0) out.push([text.slice(0, x), c]);
      out.push([text.slice(x, y), (c + ' ' + cls).trim()]);
      if (y < text.length) out.push([text.slice(y), c]);
    }
    return out;
  }

  function highlight(text, problems) {
    const lines = (text || '').split('\n');
    const toks = tokenize(lines);
    const byLine = {};
    for (const p of problems || []) (byLine[p.line] = byLine[p.line] || []).push(p);
    let html = '';
    for (let n = 0; n < lines.length; n++) {
      let segs = toks[n];
      const ps = byLine[n + 1] || [];
      let rowCls = '';
      for (const p of ps) {
        const err = p.sev === 'error';
        rowCls = err || !rowCls ? (err ? ' cl-err' : ' cl-warn') : rowCls;
        const from = Math.max(0, (p.col || 1) - 1);
        let to = from + Math.max(1, p.len || 1);
        if (from >= lines[n].length) { segs = segs.concat([[' ', '']]); to = from + 1; }
        segs = mark(segs, from, to, err ? 'y-err' : 'y-warn');
      }
      const inner = segs.map(([t, c]) => c ? `<span class="${c}">${esc(t)}</span>` : esc(t)).join('');
      html += `<div class="cl${rowCls}"><span class="cl-n">${n + 1}</span>${inner}</div>`;
    }
    return html;
  }

  // character offset of line:col (1-based) in text
  function offsetOf(text, line, col) {
    const lines = text.split('\n');
    let off = 0;
    for (let i = 0; i < line - 1 && i < lines.length; i++) off += lines[i].length + 1;
    return off + Math.max(0, col - 1);
  }

  function applyFixes(text, fixes) {
    const sorted = fixes.slice().sort((a, b) => (b.line - a.line) || (b.col - a.col));
    for (const f of sorted) {
      const at = offsetOf(text, f.line, f.col);
      text = text.slice(0, at) + f.text + text.slice(at + f.len);
    }
    return text;
  }

  // Tab = 2 spaces, Enter keeps the indentation (one level deeper after "key:")
  function onKey(e) {
    const ta = e.target;
    if (e.isComposing || e.altKey || e.ctrlKey || e.metaKey) return;
    let ins = null;
    if (e.key === 'Tab' && !e.shiftKey) ins = '  ';
    else if (e.key === 'Enter' && !e.shiftKey) {
      const before = ta.value.slice(0, ta.selectionStart);
      const line = before.slice(before.lastIndexOf('\n') + 1);
      const m = line.match(/^(\s*)(-\s+)?/);
      let ind = m[1] + (m[2] ? ' '.repeat(m[2].length) : '');
      const code = line.replace(/\s+#.*$/, '');
      if (/:\s*$/.test(code) || /:\s*[|>][-+0-9]*\s*$/.test(code)) ind += '  ';
      ins = '\n' + ind;
    }
    if (ins === null) return;
    e.preventDefault();
    let ok = false;
    try { ok = document.execCommand('insertText', false, ins); } catch (_) { ok = false; }
    if (!ok) {
      ta.setRangeText(ins, ta.selectionStart, ta.selectionEnd, 'end');
      ta.dispatchEvent(new Event('input', { bubbles: true }));
    }
  }

  window.AMP_YAML = { highlight, offsetOf, applyFixes, onKey, tokenize };
})();
