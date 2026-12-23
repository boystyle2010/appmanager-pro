/* AppManager Pro — phần app-update.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // Kiểm tra bản mới cho riêng một app (menu ⋯)
        // ---------------- Quét lỗ hổng (0.26, Trivy) ----------------
        vuln: { data: null, modal: { open: false, app: null, detail: null, loading: false, sev: 'ALL', fixable: false }, timer: null },
        _vulnLoaded: false,
        async loadVulns() {
          try {
            const r = await fetch('/api/vulns'); if (!r.ok) return;
            const prevRunning = this.vuln.data?.state?.running;
            this.vuln.data = await r.json();
            const st = this.vuln.data.state || {};
            clearTimeout(this.vuln.timer);
            if (st.running || st.installing) this.vuln.timer = setTimeout(() => this.loadVulns(), 2500);
            else if (prevRunning && this.vuln.modal.open && this.vuln.modal.app) this.openVulns(this.vuln.modal.app, true);
          } catch (_) {}
        },
        // Số lỗi CHƯA chấp nhận ở các mức đang báo; onCard: thẻ app (có thể tắt trong cài đặt)
        vulnBadge(app, onCard = false) {
          const d = this.vuln.data; const r = d?.apps?.[app.name];
          if (!r || r.error || !d.settings) return null;
          if (onCard && d.settings.card_badge === false) return null;
          const src = d.settings.fixable_only ? (r.open_fixable || r.fixable) : (r.open || r.counts);
          const n = d.settings.severities.reduce((t, s) => t + (src?.[s] || 0), 0);
          if (!n) return null;
          const crit = (src?.CRITICAL || 0) > 0;
          return { n, crit, title: this.t('vulnBadgeTitle').replace('{n}', n) };
        },
        vulnSevLabel(s) { return this.t('sev_' + s); },
        vulnSevCls(s) {
          return { CRITICAL: 'bg-rose-500/20 text-rose-300 border-rose-400/45', HIGH: 'bg-orange-500/20 text-orange-300 border-orange-400/45',
                   MEDIUM: 'bg-amber-500/15 text-amber-300 border-amber-400/35', LOW: 'bg-sky-500/15 text-sky-300 border-sky-400/30',
                   UNKNOWN: 'bg-white/5 text-muted border-[var(--glass-border)]' }[s] || '';
        },
        async openVulns(app, silent = false) {
          const m = this.vuln.modal;
          if (!silent) Object.assign(m, { open: true, app, detail: null, loading: true, sev: 'ALL', fixable: false });
          try {
            const r = await fetch(`/api/vulns/${encodeURIComponent(app.name)}`);
            m.detail = r.ok ? await r.json() : null;
          } catch (_) { m.detail = null; }
          m.loading = false;
        },
        vulnFindings() {
          const m = this.vuln.modal; const f = m.detail?.findings || [];
          return f.filter(x => (m.sev === 'ALL' || x.severity === m.sev) && (!m.fixable || x.fixed));
        },
        async scanVulns(name = '') {
          const { res, data } = await this._postJson('/api/vulns/scan', { name, force: true });
          if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
          this.showToast(data.busy ? this.t('vulnBusy') : this.t('vulnStarted'));
          this.loadVulns();
        },
        async saveVulnSettings(patch) {
          const { res, data } = await this._postJson('/api/vulns/settings', patch);
          if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
          if (this.vuln.data) this.vuln.data.settings = data.settings;
        },
        async installTrivy() {
          const { res, data } = await this._postJson('/api/vulns/install', {});
          if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
          this.loadVulns();
        },
        uninstallTrivy() {
          this.askConfirm({ tone: 'danger', title: this.t('vulnUninstall'), message: this.t('vulnUninstallMsg'), confirmLabel: this.t('vulnUninstall'),
            onConfirm: async () => {
              const { res, data } = await this._postJson('/api/vulns/uninstall', {});
              if (!res.ok) this.showToast(data.detail || 'Failed');
              this.loadVulns();
            } });
        },
        // Chấp nhận lỗi hiện có của 1 app (image bên thứ ba): ẩn huy hiệu tới khi có lỗi mới
        async acceptVulns(app, accept = true) {
          const { res, data } = await this._postJson('/api/vulns/accept', { name: app.name, accept });
          if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
          this.showToast(accept ? this.t('vulnAccepted') : this.t('vulnUnaccepted'));
          await this.loadVulns();
          await this.openVulns(app, true);
        },
        // Link báo lỗi cho nhà phát triển (trang Issues nếu là GitHub / GitLab)
        vulnReportUrl(app) {
          const u = String(app?.source_url || '').replace(/\.git$/, '').replace(/\/+$/, '');
          if (!/^https?:\/\//.test(u)) return '';
          return /^https:\/\/(github\.com|gitlab\.com)\/[^/]+\/[^/]+$/.test(u) ? u + '/issues' : u;
        },
        vulnApps() {
          const d = this.vuln.data; if (!d?.apps) return [];
          const byName = Object.fromEntries((this.apps || []).map(a => [a.name, a]));
          const rank = (r) => { const c = r.open || r.counts || {}; return -((c.CRITICAL || 0) * 1e6 + (c.HIGH || 0) * 1e3 + (c.MEDIUM || 0)); };
          return Object.entries(d.apps).map(([name, r]) => ({ name, r, app: byName[name] || { name, title: name } }))
            .sort((x, y) => rank(x.r) - rank(y.r));
        },

        async checkOneApp(app) {
          if (this.checkingOne[app.name]) return;
          this.checkingOne = { ...this.checkingOne, [app.name]: true };
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(app.name)}/check`, {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            await this.loadApps();
            if (data.error && !data.has_update) this.showToast(`${app.title}: ${data.error}`);
            else this.showToast(`${app.title}: ` + (data.has_update ? this.t('checkOneNew').replace('{v}', data.app?.remote_version || '') : this.t('checkOneLatest')));
          } catch (err) { this.showToast(err.message); }
          finally { const c = { ...this.checkingOne }; delete c[app.name]; this.checkingOne = c; }
        },

        async saveAppPref() {
          if (!this.updateModal.app) return;
          await fetch(`/api/apps/${encodeURIComponent(this.updateModal.app.name)}/prefs`, {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ auto_update: this.updateModal.autoUpdate })
          });
          this.showToast(this.t('autoUpdateSavedToast'));
          await this.loadApps();
        },

        // Quy tắc tự cập nhật (0.20)
        togglePolicyDay(d) {
          const p = this.updateModal.policy;
          let days = (p.days || []).length ? [...p.days] : [0, 1, 2, 3, 4, 5, 6];
          days = days.includes(d) ? days.filter(x => x !== d) : [...days, d].sort();
          if (!days.length) return;  // ít nhất 1 ngày
          p.days = days.length === 7 ? [] : days;
          this.saveAppPolicy();
        },

        async saveAppPolicy() {
          const m = this.updateModal;
          if (!m.app || !m.policy) return;
          m.policySaving = true;
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(m.app.name)}/prefs`, { policy: m.policy });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            await this.loadApps();
            const fresh = this.apps.find(a => a.name === m.app.name);
            if (fresh) m.app = { ...m.app, auto_hold: fresh.auto_hold, policy: fresh.policy };
          } catch (err) { this.showToast(err.message); }
          finally { m.policySaving = false; }
        },

        holdText(h) {
          if (!h) return '';
          if (h.code === 'wait') return this.t('holdWait').replace('{n}', h.days_left);
          if (h.code === 'level') return this.t('holdLevel').replace('{to}', h.to || '?').replace('{kind}', this.t('chg_' + h.change));
          if (h.code === 'unknown_version') return this.t('holdUnknown');
          return '';
        },

        async toggleSkipUpdate() {
          const app = this.updateModal.app;
          if (!app) return;
          const nextToken = app.is_skipped ? '' : (app.skip_token || '');
          await fetch(`/api/apps/${encodeURIComponent(app.name)}/prefs`, {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ skipped_digest: nextToken })
          });
          this.showToast(nextToken
            ? this.t('versionSkippedToast')
            : this.t('versionUnskippedToast'));
          await this._fetchAppDetails(app.name, false);
          await this.loadApps();
        },

        async saveCustomRepo() {
          if (!this.updateModal.app) return;
          const repo = (this.updateModal.customRepo || '').trim();
          const name = this.updateModal.app.name;
          this.updateModal.loading = true;
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(name)}/prefs`, { custom_repo: repo });
            if (!res.ok) throw new Error(data.detail || 'Failed to save repository');
            await this._fetchAppDetails(name, false);
            await this.loadApps();
            this.showToast(this.t('repoSavedToast'));
          } catch (err) {
            this.showToast(err.message);
          } finally {
            this.updateModal.loading = false;
          }
        },

        closeUpdateModal() {
          const m = this.updateModal;
          // Đóng khi đang cập nhật = chạy nền (máy chủ vẫn làm tiếp, kết quả báo bằng toast)
          if (m.updating) { this.runUpdateInBackground(); return; }
          // Đang xem changelog app khác: đóng sheet, giữ tiến trình nền
          if (m.browse && this.liveUpdate && this.liveUpdate !== m) {
            m.open = false;
            const job = this.liveUpdate;
            this.updateModal = job;
            job.open = false;
            return;
          }
          m.open = false;
          m.bg = false; m.bgResult = '';
          if (this.liveUpdate === m) this.liveUpdate = null;
        },

        runUpdateInBackground() {
          const m = (this.liveUpdate && this.liveUpdate.updating) ? this.liveUpdate : this.updateModal;
          if (!m.updating) return;
          m.bg = true;
          m.open = false;
          m.browse = false;
          this.liveUpdate = m;
          if (this.updateModal !== m) this.updateModal = m;
          this.showToast(this.tf('upd_bg_toast', { app: m.app?.title || m.app?.name || '' }));
        },

        reopenBgUpdate() {
          const job = this.liveUpdate || this.updateModal;
          this.updateModal = job;
          job.browse = false;
          job.bg = false;
          job.bgResult = '';
          job.open = true;
        },

        // Kết thúc khi đang chạy nền: toast kết quả; lỗi / quay về bản cũ thì giữ nút nổi để xem lại
        _bgUpdateFinished(slot) {
          slot = slot || this.liveUpdate || this.updateModal;
          const out = this.updProg(slot).outcome || 'failed';
          const name = slot.app?.title || slot.app?.name || '';
          this.showToast(this.tf('upd_bg_done_' + (['success', 'same', 'warn', 'rolledback'].includes(out) ? out : 'failed'), { app: name }));
          slot.bg = false;
          slot.bgResult = ['success', 'same'].includes(out) ? '' : out;
          if (!slot.bgResult && this.liveUpdate === slot) this.liveUpdate = null;
        },

        // ---------------- Helpers ----------------
        wsUrl(path) {
          const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
          return `${proto}//${window.location.host}${path}`;
        },

        async _postJson(url, body) {
          const res = await fetch(url, {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body || {})
          });
          let data = {};
          try { data = await res.json(); } catch (_) {}
          if (res.status === 401) { window.location.href = '/login'; }
          return { res, data };
        },

        _scrollRef(name) {
          this.$nextTick(() => { const b = this.$refs[name]; if (b) b.scrollTop = b.scrollHeight; });
        },

        // Sau self-update: chờ container khởi động lại rồi tải lại trang
        async _waitAndReload() {
          this.showToast(this.t('restartingToast'));
          await new Promise(r => setTimeout(r, 8000));
          for (let i = 0; i < 40; i++) {
            try {
              const res = await fetch('/manifest.json', { cache: 'no-store' });
              if (res.ok) { window.location.reload(); return; }
            } catch (_) {}
            await new Promise(r => setTimeout(r, 2000));
          }
          window.location.reload();
        },

        // ---------------- Start / Stop / Restart ----------------
        async runAction(app, action) {
          this.busyId = app.id;
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(app.id)}/${action}`);
            if (!res.ok) throw new Error(data.detail || 'Action failed');
            const label = { start: this.t('start'), stop: this.t('stop'), restart: this.t('restart'), kill: this.t('kill') }[action] || action;
            this.showToast(`${app.title}: ${label} ✓`);
            await this.loadApps();
          } catch (err) {
            this.showToast(err.message);
          } finally {
            this.busyId = null;
          }
        },

        // ---------------- Logs: trực tiếp / theo khoảng thời gian, tìm, lọc mức, tải về (0.21) ----------------
        openLogs(app, server = null) {
          this._closeLogWs();
          this.logModal = { open: true, title: app.title, containerName: app.name, lines: '', ws: null,
                            mode: server ? '1h' : 'live', q: '', level: '', server, loading: false, info: null, error: '' };
          if (server) this.fetchLogs(); else this._openLogWs();
        },

        _openLogWs() {
          const m = this.logModal;
          const ws = new WebSocket(this.wsUrl(`/ws/logs/${encodeURIComponent(m.containerName)}`));
          m.ws = ws; m.lines = ''; m.info = null; m.error = '';
          ws.onmessage = (event) => {
            if (this.logModal.ws !== ws) return;
            let next = this.logModal.lines + event.data;
            if (next.length > 200000) next = next.slice(-150000);
            this.logModal.lines = next;
            const box = this.$refs.logBox;
            const nearBottom = !box || (box.scrollHeight - box.scrollTop - box.clientHeight < 80);
            if (nearBottom) this._scrollRef('logBox');
          };
          ws.onclose = (event) => {
            if (this.logModal.ws !== ws) return;
            if (event.code === 4401) { window.location.href = '/login'; }
          };
        },

        _closeLogWs() {
          if (this.logModal.ws) { try { this.logModal.ws.close(); } catch (_) {} }
          this.logModal.ws = null;
        },

        _logBase() {
          const m = this.logModal, n = encodeURIComponent(m.containerName);
          return m.server ? `/api/servers/${m.server.id}/apps/${n}/logs` : `/api/apps/${n}/logs`;
        },

        _logParams(range) {
          const m = this.logModal;
          return new URLSearchParams({ range, q: m.q.trim(), level: m.level }).toString();
        },

        setLogMode(mode) {
          const m = this.logModal;
          m.mode = mode;
          if (mode === 'live') { this._openLogWs(); return; }
          this._closeLogWs();
          this.fetchLogs();
        },

        setLogLevel(lv) {
          this.logModal.level = lv;
          if (this.logModal.mode !== 'live') this.fetchLogs();
        },

        onLogQuery() {
          clearTimeout(this._logQT);
          if (this.logModal.mode !== 'live') this._logQT = setTimeout(() => this.fetchLogs(), 450);
        },

        async fetchLogs() {
          const m = this.logModal, key = `${m.containerName}|${m.mode}|${m.q}|${m.level}`;
          m.loading = true; m.error = '';
          try {
            const res = await fetch(`${this._logBase()}?${this._logParams(m.mode)}&limit=3000`);
            const data = await res.json().catch(() => ({}));
            if (key !== `${m.containerName}|${m.mode}|${m.q}|${m.level}`) return;  // đã đổi bộ lọc trong lúc chờ
            if (!res.ok) throw new Error(data.detail || 'Failed');
            m.lines = data.text || ''; m.info = data;
            this._scrollRef('logBox');
          } catch (err) { m.error = err.message; m.lines = ''; m.info = null; }
          finally { m.loading = false; }
        },

        // Mức của một dòng log (giống app/core/logs.py) — dùng để lọc khi xem trực tiếp
        _logLevelOf(text) {
          if (/\b(error|err|fatal|fail(?:ed|ure)?|crit(?:ical)?|panic|emerg|alert|exception|traceback|segfault)\b|\[(?:e|err|error|fatal|crit)\]|\blevel=(?:error|fatal|crit)/i.test(text)) return 'error';
          if (/\b(warn(?:ing)?|deprecated)\b|\[(?:w|warn|warning)\]|\blevel=warn/i.test(text)) return 'warn';
          return '';
        },

        // Nội dung hiển thị: xem trực tiếp thì lọc ngay trên trình duyệt; theo khoảng thời gian thì máy chủ đã lọc
        logView() { return this._logShortTimes(this._logFiltered()); },

        // Log có mã màu ANSI (Portainer, Go, Node…) -> HTML có màu. Mọi chữ được escape trước; chỉ thêm <span style> của mình.
        logHtml() {
          const text = this.logView();
          return text ? this._ansiToHtml(text) : '';
        },

        _ansiToHtml(text) {
          const esc = t => t.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
          const base = ['#4b5563', '#f87171', '#4ade80', '#facc15', '#60a5fa', '#e879f9', '#22d3ee', '#e5e7eb'];
          const bright = ['#9ca3af', '#fca5a5', '#86efac', '#fde047', '#93c5fd', '#f0abfc', '#67e8f9', '#ffffff'];
          const c256 = n => {
            if (n < 8) return base[n];
            if (n < 16) return bright[n - 8];
            if (n >= 232) { const v = 8 + (n - 232) * 10; return `rgb(${v},${v},${v})`; }
            n -= 16; const k = [0, 95, 135, 175, 215, 255];
            return `rgb(${k[Math.floor(n / 36)]},${k[Math.floor(n / 6) % 6]},${k[n % 6]})`;
          };
          let st = {}, out = '';
          // Bỏ mã điều khiển không phải màu (con trỏ, xoá dòng, tiêu đề OSC); giữ lại mã màu SGR "ESC[...m"
          const clean = text.replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, '').replace(/\x1b\[[0-9;?]*[ -\/]*[@-ln-~]/g, '').replace(/\x1b[@-Z\\-_]/g, '');
          const parts = clean.split(/\x1b\[([0-9;]*)m/);
          for (let i = 0; i < parts.length; i++) {
            if (i % 2) {
              const codes = parts[i] === '' ? [0] : parts[i].split(';').map(Number);
              for (let j = 0; j < codes.length; j++) {
                const c = codes[j];
                if (c === 0) st = {};
                else if (c === 1) st.b = 1; else if (c === 2) st.d = 1; else if (c === 3) st.i = 1; else if (c === 4) st.u = 1;
                else if (c === 22) { delete st.b; delete st.d; } else if (c === 23) delete st.i; else if (c === 24) delete st.u;
                else if (c >= 30 && c <= 37) st.fg = base[c - 30]; else if (c >= 90 && c <= 97) st.fg = bright[c - 90];
                else if (c === 39) delete st.fg;
                else if (c === 38 && codes[j + 1] === 5) { st.fg = c256(codes[j + 2] || 0); j += 2; }
                else if (c === 38 && codes[j + 1] === 2) { st.fg = `rgb(${codes[j + 2] || 0},${codes[j + 3] || 0},${codes[j + 4] || 0})`; j += 4; }
                else if (c === 48) j += codes[j + 1] === 5 ? 2 : codes[j + 1] === 2 ? 4 : 0;  // nền: bỏ qua (nền tối của cửa sổ log)
              }
              continue;
            }
            if (!parts[i]) continue;
            const css = [st.fg && `color:${st.fg}`, st.b && 'font-weight:700', st.d && 'opacity:.6', st.i && 'font-style:italic', st.u && 'text-decoration:underline'].filter(Boolean).join(';');
            out += css ? `<span style="${css}">${esc(parts[i])}</span>` : esc(parts[i]);
          }
          return out;
        },

        // Thời gian Docker (2026-11-26T22:33:48.414222022Z) -> giờ máy ngắn gọn "26/11 22:33:48" cho màn hình điện thoại
        _logShortTimes(text) {
          if (!text) return text;
          const pad = n => String(n).padStart(2, '0');
          return text.replace(/^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?Z /gm, (all, base) => {
            const d = new Date(base + 'Z');
            return isNaN(d) ? all : `${pad(d.getDate())}/${pad(d.getMonth() + 1)} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())} `;
          });
        },

        _logFiltered() {
          const m = this.logModal;
          if (m.mode !== 'live' || (!m.q.trim() && !m.level)) return m.lines;
          const words = m.q.trim().toLowerCase().split(/\s+/).filter(Boolean);
          const inc = words.filter(w => !(w.startsWith('-') && w.length > 1)), exc = words.filter(w => w.startsWith('-') && w.length > 1).map(w => w.slice(1));
          let prev = '';
          return m.lines.split('\n').filter(line => {
            const text = line.replace(/\x1b\[[0-9;?]*[ -\/]*[@-~]/g, '').replace(/^\d{4}-\d\d-\d\dT[\d:.]+Z?\s?/, '');
            let lv = this._logLevelOf(text);
            if (!lv && /^[ \t]/.test(text) && prev) lv = prev;
            prev = lv;
            if (m.level === 'error' && lv !== 'error') return false;
            if (m.level === 'warn' && !lv) return false;
            const low = text.toLowerCase();
            return inc.every(w => low.includes(w)) && !exc.some(w => low.includes(w));
          }).join('\n');
        },

        logInfoText() {
          const m = this.logModal, i = m.info;
          if (m.mode === 'live') {
            if (!m.q.trim() && !m.level) return this.t('logLiveHint');
            const v = this._logFiltered();
            return this.t('logMatched').replace('{n}', v ? v.split('\n').filter(Boolean).length : 0);
          }
          if (!i) return '';
          let s = this.t('logMatched').replace('{n}', i.matched) + ' · ' + this.t('logScanned').replace('{n}', i.scanned);
          if (i.truncated) s += ' · ' + this.t('logTruncated');
          if (i.capped) s += ' · ' + this.t('logCapped');
          return s;
        },

        downloadLogs() {
          const m = this.logModal, range = m.mode === 'live' ? '24h' : m.mode;
          const a = document.createElement('a');
          a.href = `${this._logBase()}/download?${this._logParams(range)}`;
          a.rel = 'noopener'; document.body.appendChild(a); a.click(); a.remove();
          this.showToast(this.t('logDownloading').replace('{r}', this.t('logRange_' + range)));
        },

        closeLogs() {
          this._closeLogWs();
          clearTimeout(this._logQT);
          this.logModal.open = false;
        },

        // ---------------- Gợi ý tag cho ô Image & Tag ----------------
        _imageRepo(ref) {
          const r = String(ref || '').split('@')[0];
          const last = r.lastIndexOf('/'), colon = r.lastIndexOf(':');
          return colon > last ? r.slice(0, colon) : r;
        },

        async toggleTagMenu() {
          const m = this.tagMenu;
          if (m.open) { m.open = false; return; }
          const img = (this.editModal.ui?.service?.image || '').trim();
          if (!img) return;
          m.open = true;
          if (m.image === img && m.items.length) return;
          m.loading = true; m.error = ''; m.items = [];
          try {
            const res = await fetch(`/api/image-tags?image=${encodeURIComponent(img)}`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            m.items = data.tags || []; m.image = img;
            if (!m.items.length) m.error = this.t('noTagsFound');
          } catch (err) { m.error = err.message; }
          finally { m.loading = false; }
        },

        pickTag(tag) {
          const s = this.editModal.ui.service;
          s.image = `${this._imageRepo(s.image)}:${tag}`;
          this.tagMenu.open = false;
          this.tagMenu.image = s.image;
          this.tagMenu.items = this.tagMenu.items.map(o => ({ ...o, current: o.tag === tag }));
        },

        // ---------------- Kênh phát hành (latest / beta ...) ----------------
        channelBadge(app) {
          const chs = app.channels || [];
          if (chs.length < 2) return null;
          const cur = chs.find(c => c.current || c.tag === app.image_tag);
          if (cur && cur.kind === 'pre') return { on: true, label: cur.channel, title: this.t('onPreChannel') };
          const pre = chs.filter(c => c.kind === 'pre');
          if (!pre.length) return null;
          // Có kênh thử nghiệm: viền nét đứt + tên kênh (BETA / DEV / RC...), nhiều kênh thì ghi "+1"
          return { on: false, label: pre[0].channel + (pre.length > 1 ? ` +${pre.length - 1}` : ''),
                   title: `${this.t('preChannelAvailable')}: ${pre.map(c => c.channel + (c.version ? ' ' + c.version : '')).join(', ')}` };
        },

        // Phiên bản hiển thị của một kênh: số phiên bản, hoặc ngày build nếu tag không ghi phiên bản (vd beszel:dev)
        // Update window: installed = latest and nothing else picked -> show one version chip, not "X → X"
        updModalSameVersion() {
            const a = this.updateModal.app;
            return !!a && !this.updateModal.preview && !a.raw_has_update && (a.remote_version || a.version) === a.version;
        },
        channelVersion(ch) {
          if (!ch) return '';
          if (ch.version) return ch.version;
          if (ch.updated) {
            const d = new Date(ch.updated.replace(' ', 'T') + (ch.updated.endsWith('Z') ? '' : 'Z'));
            if (!isNaN(d)) return `build ${d.toLocaleDateString(this.locale(), { day: '2-digit', month: '2-digit' })}`;
          }
          return ch.tag;
        },

        // Kênh của changelog đang hiển thị: kênh đang xem trước, hoặc kênh app đang chạy (nếu app có nhiều kênh)
        changelogChannel() {
          const m = this.updateModal;
          if (m.preview) return m.preview;
          const chs = m.app?.channels || [];
          return chs.length > 1 ? (chs.find(c => c.current || c.tag === m.app.image_tag) || null) : null;
        },

        confirmChannelSwitch(ch) {
          const app = this.updateModal.app;
          if (!app || this.updateModal.updating) return;
          if (ch.current || ch.tag === app.image_tag) { if (this.updateModal.preview) this.cancelChannelPreview(); return; }
          if (this.updateModal.preview?.tag === ch.tag) return;
          const toPre = ch.kind === 'pre';
          const curCh = (app.channels || []).find(c => c.current || c.tag === app.image_tag);
          const variantMsg = (ch.variant || curCh?.variant) ? this.t('switchVariantMsg') + ' ' : '';
          this.askConfirm({
            tone: toPre ? 'danger' : 'update',
            title: `${this.t('switchChannelTitle')} ${(ch.label || ch.channel).toUpperCase()}${ch.version ? ' (' + ch.version + ')' : ''}?`,
            message: `${app.image_tag} → ${ch.tag}. ${variantMsg}${toPre ? this.t('switchToPreMsg') : this.t('switchToStableMsg')} ${this.t('switchChannelMsg')}`,
            confirmLabel: this.t('switchChannel'), onConfirm: () => this.previewChannel(ch)
          });
        },

        // Chọn kênh: chỉ tải changelog của kênh đó; cập nhật thật khi người dùng bấm nút cập nhật
        async previewChannel(ch) {
          const m = this.updateModal;
          m.preview = ch; m.loading = true;
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(m.app.name)}/channel-preview?tag=${encodeURIComponent(ch.tag)}`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            if (m.preview?.tag !== ch.tag) return;
            m.releaseTag = data.release_tag || ch.version || ch.tag;
            m.releaseUrl = data.release_url || m.releaseUrl;
            m.changelogError = data.changelog ? '' : (data.error || '');
            const cleaned = data.changelog ? this._cleanChangelog(data.changelog) : '';
            m.changelogHtml = cleaned ? this._renderMarkdown(cleaned) : '';
          } catch (err) { this.showToast(err.message); }
          finally { m.loading = false; }
        },

        // ---------------- Chọn phiên bản (lên / xuống bất kỳ phiên bản gần đây) ----------------
        _verNums(v) {
          const m = String(v || '').match(/(\d+(?:\.\d+)*)/);
          return m ? m[1].split('.').map(Number) : null;
        },
        // <0: a cũ hơn b, >0: mới hơn, 0: bằng; null nếu không so được
        compareVersions(a, b) {
          const x = this._verNums(a), y = this._verNums(b);
          if (!x || !y) return null;
          for (let i = 0; i < Math.max(x.length, y.length); i++) {
            const d = (x[i] || 0) - (y[i] || 0);
            if (d) return d;
          }
          return 0;
        },
        isOlderVersion(item) {
          if (!item || item.kind === 'channel' || item.current) return false;
          const c = this.compareVersions(item.version || item.tag, this.updateModal.app?.version);
          return c !== null && c < 0;
        },

        async openVersionPicker() {
          const app = this.updateModal.app;
          if (!app || this.updateModal.updating) return;
          const p = this.versionPicker;
          p.open = true; p.loading = true; p.error = ''; p.items = []; p.selected = '';
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(app.name)}/versions`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            p.items = data.tags || [];
            const firstOther = p.items.find(x => !x.current && x.kind === 'version');
            p.selected = this.updateModal.preview?.tag || firstOther?.tag || '';
          } catch (err) { p.error = err.message; }
          finally { p.loading = false; }
        },

        // Từ menu ⋯: mở cửa sổ cập nhật rồi mở luôn bảng chọn phiên bản
        async openVersionPickerFor(app) {
          await this.openUpdateModal(app);
          this.openVersionPicker();
        },

        pickVersion() {
          const p = this.versionPicker;
          const item = p.items.find(x => x.tag === p.selected);
          p.open = false;
          if (!item) return;
          if (item.current) { if (this.updateModal.preview) this.cancelChannelPreview(); return; }
          this.previewChannel({ tag: item.tag, channel: item.version || item.tag, kind: 'version',
                                version: item.version || '', older: this.isOlderVersion(item) });
        },

        async cancelChannelPreview() {
          this.updateModal.preview = null;
          await this._fetchAppDetails(this.updateModal.app.name, false);
        },

        // ---------------- Update 1 app (WebSocket Terminal) ----------------
        startAppUpdate(forceTag = '') {
          if (this.batchModal.running || (this.liveUpdate && this.liveUpdate.updating && this.liveUpdate !== this.updateModal)) {
            this.showUpdateBusy();
            return;
          }
          const app = this.updateModal.app;
          if (!app || this.updateModal.updating) return;
          const slot = this.updateModal;
          slot.browse = false;
          this.liveUpdate = slot;
          slot.updating = true;
          slot.updateLogs = '';
          slot.showLog = false;   // mặc định: giao diện tiến trình mới; log chi tiết khi bấm "Xem chi tiết"
          slot.closed = false;
          slot.run = Date.now();
          let selfUpdate = false;
          const ticker = setInterval(() => { slot.tick++; }, 500);  // bước kiểm tra sức khoẻ tăng theo thời gian
          this._updAnimate(slot);

          const q = forceTag ? `?tag=${encodeURIComponent(forceTag)}` : '';
          const ws = new WebSocket(this.wsUrl(`/ws/update/${encodeURIComponent(app.name)}${q}`));
          slot.ws = ws;

          ws.onmessage = (event) => {
            let text = event.data;
            if (text.includes('__SELF_UPDATE_RELOAD__')) {
              selfUpdate = true;
              text = text.replace('__SELF_UPDATE_RELOAD__\n', '').replace('__SELF_UPDATE_RELOAD__', '');
            }
            slot.updateLogs += text;
            if (this.updateModal === slot) this._scrollRef('updateLogBox');
          };

          ws.onclose = async (event) => {
            clearInterval(ticker);
            slot.updating = false;
            slot.closed = true;
            slot.ws = null;
            if (event.code === 4401) { window.location.href = '/login'; return; }
            if (selfUpdate) { this._waitAndReload(); return; }
            const viewingJob = this.updateModal === slot;
            if (!viewingJob || (slot.bg && !slot.open)) this._bgUpdateFinished(slot);
            slot.preview = null;  // đã chuyển xong -> bỏ trạng thái "xem trước", không hiện lại nút chuyển
            await this.loadApps();
            if (viewingJob && slot.open && slot.app) {
              // phần đầu cửa sổ (image / phiên bản) lấy ngay số liệu mới, không chờ tải lại changelog
              const fresh = this.apps.find(a => a.name === slot.app.name);
              if (fresh) slot.app = { ...slot.app, ...fresh };
              await this._fetchAppDetails(slot.app.name, false);
            }
            if (!slot.bgResult && !slot.updating && this.liveUpdate === slot && !slot.open) this.liveUpdate = null;
          };

          ws.onerror = () => {
            slot.updateLogs += '\n[ERROR] WebSocket connection failed.\n';
          };
        },

        // Bước + % đang chạy của 1 lần cập nhật, đọc từ log (st giữ healthAt: lúc bắt đầu kiểm tra sức khoẻ)
        _logStage(log, st) {
          let stage = 'start', pct = 4;
          const b = log.lastIndexOf('Backing up');
          if (b >= 0) { stage = 'backup'; pct = log.indexOf('archive', b) >= 0 ? 18 : 10; }
          const pull = Math.max(...['$ docker compose pull', '$ docker pull', 'Pulling '].map(k => log.lastIndexOf(k)));
          let layers = 0;
          if (pull >= 0) {
            for (const k of ['Pull complete', 'Pulled', 'Already exists', 'Download complete']) {
              let i = pull; while ((i = log.indexOf(k, i)) >= 0) { layers++; i += k.length; }
            }
            stage = 'pull'; pct = 22 + Math.min(33, layers * 3);
          }
          if (Math.max(...['$ docker compose up', '==> Creating ', '==> Stopping '].map(k => log.lastIndexOf(k))) > pull) { stage = 'recreate'; pct = 60; }
          const h = log.lastIndexOf('Checking the new container');
          if (h >= 0) {
            const mm = /Checking the new container[^\n]*? for (\d+)s/.exec(log.slice(h));
            const win = mm ? +mm[1] : 30;
            if (!st.healthAt) st.healthAt = Date.now();
            stage = 'health'; pct = 70 + Math.floor(Math.min(1, (Date.now() - st.healthAt) / 1000 / Math.max(1, win)) * 24);
          }
          return { stage, pct, layers };
        },
        // Tiến trình cập nhật 1 app, đọc từ log (giống jobs._progress ở máy chủ — Home OS dùng bản đó):
        // sao lưu → tải image → tạo lại → kiểm tra sức khoẻ (theo thời gian) → xong; kèm kết quả khi kết thúc.
        updProg(m) {
          if (!m || typeof m.updateLogs !== 'string') {
            const vis = this.updateModal;
            m = (vis && (vis.updating || vis.updateLogs)) ? vis : (this.liveUpdate || vis);
          }
          const tick = m.tick;  // phụ thuộc reactive để bước kiểm tra sức khoẻ tăng dần
          const log = m.updateLogs || '';
          const st = window.__ampUpd && window.__ampUpd.run === m.run ? window.__ampUpd : (window.__ampUpd = { run: m.run, pct: 0, healthAt: 0, memo: null });
          const key = log.length + '|' + tick + '|' + m.updating + '|' + m.closed;
          if (st.memo && st.memo.key === key) return st.memo.v;
          let { stage, pct, layers } = this._logStage(log, st);
          const self = log.includes('Helper launched');
          if (self) { stage = 'self'; pct = Math.max(pct, 55); }
          const rolling = log.includes('Rolling back') || log.includes('Rolled back');
          if (rolling) { stage = 'rollback'; pct = Math.max(pct, 85); }
          else if (log.includes('Refreshing update status')) { stage = 'finish'; pct = 97; }
          // kết quả (chỉ khi kết nối đã đóng)
          let outcome = '', from = '', to = '', err = '', cs = null;
          const ok = /updated successfully \((.*?) -> (.*?)\)!/.exec(log);
          const errs = log.split('\n').filter(l => l.startsWith('[ERROR]')).map(l => l.replace(/^\[ERROR\]\s*/, ''));
          err = errs.length ? errs[errs.length - 1] : '';
          if (m.closed && !self) {
            if (ok) { outcome = 'success'; from = ok[1]; to = ok[2]; }
            else if (log.includes('Rolled back:')) outcome = 'rolledback';
            else if ((cs = /Container status after update: ([^.\n]+)/.exec(log))) { outcome = 'warn'; err = cs[1]; }
            else if (log.includes('nothing to do')) outcome = 'same';
            else outcome = 'failed';
            if (outcome === 'success' || outcome === 'same') { stage = 'done'; pct = 100; }
            else if (outcome === 'warn') { stage = 'done'; pct = 100; }
            else pct = 100;   // vòng tròn đầy, màu theo kết quả
          }
          pct = Math.max(pct, st.pct); st.pct = pct;
          const order = ['backup', 'pull', 'recreate', 'health', 'done'];
          const idx = { start: 0, backup: 0, pull: 1, recreate: 2, health: 3, rollback: 3, finish: 3, self: 2, done: 4 }[stage] ?? 0;
          // dòng log mới nhất có nghĩa (hiện mờ dưới tên bước)
          const lines = log.split('\n').map(l => l.trim()).filter(l => l && !/^[-=\s]*$/.test(l));
          let detail = (lines[lines.length - 1] || '').replace(/^==>\s*/, '').replace(/^\$\s*/, '$ ');
          if (detail.length > 140) detail = detail.slice(0, 137) + '…';
          const v = { stage, pct, idx, order, layers, outcome, from, to, err, detail, self,
                      failedAt: outcome === 'failed' || outcome === 'rolledback' ? idx : -1 };
          st.memo = { key, v };
          return v;
        },
        // Số % chạy mượt khi vòng đang ở trên màn. Khi cập nhật đã thu nền (hoặc iOS đã khoá màn),
        // không ghi Alpine mỗi khung hình — cây tiến trình đã tháo khỏi DOM, viên thuốc vẽ thẳng lên SVG
        // nên quỹ đạo / quầng sáng / thanh % không bị cắt, danh sách vẫn cuộn mượt.
        _updAnimate(m) {
          if (!m || typeof m.updateLogs !== 'string') m = this.liveUpdate || this.updateModal;
          const run = m.run;
          m.shown = 0;
          let last = performance.now();
          let v = 0;
          let published = -1;
          let pill = null;
          const paintPill = (val) => {
            if (!pill || !pill.isConnected) pill = document.querySelector('[data-upd-pill]');
            if (pill) pill.setAttribute('stroke-dasharray', (val >= 100 ? 100 : val).toFixed(1) + ' 100');
          };
          const advance = (dt, p) => {
            const target = p.outcome ? 100 : p.pct;
            if (v < target) {
              v += Math.min(target - v, Math.max(6, Math.min(60, (target - v) * 3)) * dt);
            } else if (!p.outcome) {
              const soft = Math.min(96, target + (p.stage === 'pull' ? 14 : 9));
              if (v < soft) v += (soft - v) * 0.12 * dt;
            }
          };
          const frame = (now) => {
            if (m.run !== run) return;
            let elapsed = Math.max(0, (now - last) / 1000);
            last = now;
            const hidden = document.hidden;
            const visible = !hidden && this.updateModal === m && !!m.open && !m.showLog;
            let p = null;
            const step = (dt) => { p = this.updProg(m); advance(dt, p); };
            if (visible && elapsed <= 0.1) step(elapsed);
            else {
              if (elapsed > 2) elapsed = 2;
              while (elapsed > 0.0001) {
                const dt = Math.min(0.1, elapsed);
                elapsed -= dt;
                step(dt);
              }
            }
            if (visible) {
              if (m.shown !== v) m.shown = v;
            } else if (!hidden) {
              paintPill(p && p.outcome ? 100 : v);
              const n = Math.floor(v);
              if (n !== published) { published = n; m.shown = v; }
            }
            if (p && p.outcome && v >= 100) { m.shown = 100; paintPill(100); return; }
            if (hidden) setTimeout(() => requestAnimationFrame(frame), 500);
            else requestAnimationFrame(frame);
          };
          requestAnimationFrame(frame);
        },
        updSucceeded() {
          const m = this.updateModal;
          return !m.updating && !!m.updateLogs && ['success', 'same', 'warn'].includes(this.updProg().outcome);
        },
        updStepState(i) {
          const p = this.updProg();
          if (p.outcome === 'success' || p.outcome === 'same' || p.outcome === 'warn') return 'done';
          if (p.failedAt === i) return p.outcome === 'rolledback' ? 'rolled' : 'failed';
          if (i < p.idx) return 'done';
          if (i === p.idx) return p.outcome ? 'pending' : 'active';
          return 'pending';
        },
        updStageText() {
          const p = this.updProg();
          if (p.outcome) return this.t('upr_out_' + p.outcome);
          return this.t('upr_st_' + p.stage);
        },

        // ---------------- Update All (Batch) ----------------
        startBatchUpdate() {
          if (this.batchModal.running) return;
          if (this.liveUpdate && this.liveUpdate.updating) { this.showUpdateBusy(); return; }
          this.batchModal = { open: true, running: true, items: [], doneCount: 0, succeeded: 0, failed: 0, logs: '', ws: null,
                              showLog: false, shown: 0, tick: 0, run: Date.now() };
          let selfUpdate = false;
          const ticker = setInterval(() => { this.batchModal.tick++; }, 500);
          this._batchAnimate();

          const ws = new WebSocket(this.wsUrl('/ws/update-all'));
          this.batchModal.ws = ws;

          ws.onmessage = (event) => {
            let msg;
            try { msg = JSON.parse(event.data); } catch (_) { return; }
            const m = this.batchModal;

            if (msg.type === 'init') {
              m.items = (msg.apps || []).map(a => ({ ...a, status: 'pending', logStart: 0, shown: 0 }));
            } else if (msg.type === 'app_start') {
              const it = m.items[msg.index];
              if (it) { it.status = 'running'; it.logStart = m.logs.length; }
            } else if (msg.type === 'log') {
              let text = msg.text || '';
              if (text.includes('__SELF_UPDATE_RELOAD__')) {
                selfUpdate = true;
                text = text.replace('__SELF_UPDATE_RELOAD__\n', '').replace('__SELF_UPDATE_RELOAD__', '');
              }
              m.logs += text;
              this._scrollRef('batchLogBox');
            } else if (msg.type === 'app_done') {
              const item = m.items[msg.index];
              if (item) {
                item.status = msg.ok ? 'success' : 'failed';
                if (msg.to_version) item.to_version = msg.to_version;
              }
              m.doneCount += 1;
            } else if (msg.type === 'complete') {
              m.succeeded = msg.succeeded || 0;
              m.failed = msg.failed || 0;
              m.running = false;
              if (msg.self_update) selfUpdate = true;
            }
          };

          ws.onclose = async (event) => {
            clearInterval(ticker);
            this.batchModal.running = false;
            this.batchModal.ws = null;
            if (event.code === 4401) { window.location.href = '/login'; return; }
            if (selfUpdate) { this._waitAndReload(); return; }
            await this.loadApps();
          };
        },

        // Tiến trình của 1 app trong lượt cập nhật hàng loạt (phần log của riêng app đó)
        batchItemProg(item) {
          if (!item) return { stage: 'start', pct: 0, detail: '' };
          if (item.status === 'success' || item.status === 'failed') return { stage: 'done', pct: 100, detail: '' };
          if (item.status !== 'running') return { stage: 'start', pct: 0, detail: '' };
          const tick = this.batchModal.tick;   // phụ thuộc reactive: bước kiểm tra sức khoẻ tăng theo thời gian
          const bs = window.__ampBatch && window.__ampBatch.run === this.batchModal.run ? window.__ampBatch : (window.__ampBatch = { run: this.batchModal.run });
          const st = bs[item.name] || (bs[item.name] = { healthAt: 0 });
          // Cùng một log và cùng một nhịp tick thì trả lại kết quả đã đọc. Có dòng mới, hoặc nửa giây của bước kiểm tra sức khoẻ, thì đọc lại.
          const key = (item.logStart || 0) + '|' + this.batchModal.logs.length + '|' + tick;
          if (st.memo && st.memo.key === key) return st.memo.v;
          const log = this.batchModal.logs.slice(item.logStart || 0);
          let { stage, pct, layers } = this._logStage(log, st);
          if (log.includes('Helper launched')) { stage = 'self'; pct = Math.max(pct, 55); }
          if (log.includes('Rolling back') || log.includes('Rolled back')) { stage = 'rollback'; pct = Math.max(pct, 85); }
          else if (log.includes('Refreshing update status')) { stage = 'finish'; pct = 97; }
          const lines = log.split('\n').map(l => l.trim()).filter(l => l && !/^[-=\s]*$/.test(l));
          let detail = (lines[lines.length - 1] || '').replace(/^==>\s*/, '').replace(/^\$\s*/, '$ ');
          if (detail.length > 140) detail = detail.slice(0, 137) + '…';
          const v = { stage, pct, detail, layers };
          st.memo = { key, v };
          return v;
        },
        // Trạng thái từng bước (sao lưu → tải → tạo lại → kiểm tra → xong) của app đang chạy trong lượt hàng loạt
        batchStepState(i) {
          const cur = this.batchCurrent();
          if (!cur) return 'pending';
          const idx = { start: 0, backup: 0, pull: 1, recreate: 2, health: 3, rollback: 3, finish: 3, self: 2, done: 4 }[this.batchItemProg(cur).stage] ?? 0;
          return i < idx ? 'done' : i === idx ? 'active' : 'pending';
        },
        batchCurrent() {
          return this.batchModal.items.find(i => i.status === 'running') || null;
        },
        // Giống _updAnimate(): % tổng và % từng app chạy mượt theo khung hình, không lùi, không giật theo bước.
        _batchAnimate() {
          const m = this.batchModal;
          const run = m.run;
          let last = performance.now();
          const frame = (now) => {
            if (m.run !== run || !m.open) return;
            let elapsed = Math.max(0, (now - last) / 1000);
            last = now;
            const hidden = document.hidden;
            const ease = (cur, target, cap, dt) => {
              if (cur < target) return cur + Math.min(target - cur, Math.max(6, Math.min(60, (target - cur) * 3)) * dt);
              if (cur < cap) return cur + (cap - cur) * 0.12 * dt;
              return cur;
            };
            const step = (dt) => {
              const n = m.items.length;
              let sum = 0, allDone = !m.running && n > 0;
              for (const it of m.items) {
                const p = this.batchItemProg(it);
                const fin = it.status === 'success' || it.status === 'failed';
                const cap = fin ? 100 : it.status === 'running' ? Math.min(96, p.pct + (p.stage === 'pull' ? 14 : 9)) : 0;
                const iv = ease(it.shown || 0, p.pct, cap, fin ? dt * 2 : dt);
                if (iv !== it.shown) it.shown = iv;
                sum += iv;
                if (iv < 100) allDone = false;
              }
              const target = !m.running ? 100 : n ? sum / n : 0;
              const bv = !m.running ? ease(m.shown, 100, 100, dt * 2) : Math.max(m.shown, target);
              if (bv !== m.shown) m.shown = bv;
              return allDone;
            };
            // Đang xem: một bước mỗi khung, giống cũ. iOS đã đẩy app ra nền: gom thời gian rồi ngủ, không vẽ 60fps.
            let allDone = false;
            if (!hidden) allDone = step(Math.min(0.1, elapsed));
            else {
              if (elapsed > 2) elapsed = 2;
              while (elapsed > 0.0001) {
                const dt = Math.min(0.1, elapsed);
                elapsed -= dt;
                allDone = step(dt);
              }
            }
            if (allDone && m.shown >= 100) return;
            if (!m.running && !m.items.length) return;
            if (hidden) setTimeout(() => requestAnimationFrame(frame), 500);
            else requestAnimationFrame(frame);
          };
          requestAnimationFrame(frame);
        },

        closeBatchModal() {
          if (this.batchModal.running) return;
          if (this.batchModal.ws) { try { this.batchModal.ws.close(); } catch (_) {} }
          this.batchModal.open = false;
        },

  };
});
