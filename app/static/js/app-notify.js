/* AppManager Pro — phần app-notify.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // ---------------- Thông báo ----------------
        notifyFields(type) {
          return {
            telegram: [{ k: 'bot_token', secret: true, ph: '123456789:AA…' }, { k: 'chat_id', ph: '123456789' }],
            discord: [{ k: 'webhook_url', secret: true, ph: 'https://discord.com/api/webhooks/…' }],
            slack: [{ k: 'webhook_url', secret: true, ph: 'https://hooks.slack.com/services/…' }],
            teams: [{ k: 'webhook_url', secret: true, ph: 'https://….logic.azure.com/workflows/…' }],
            googlechat: [{ k: 'webhook_url', secret: true, ph: 'https://chat.googleapis.com/v1/spaces/…' }],
            mattermost: [{ k: 'webhook_url', secret: true, ph: 'https://mattermost.example.com/hooks/…' }],
            matrix: [{ k: 'server', ph: 'https://matrix.org' }, { k: 'access_token', secret: true, ph: 'syt_…' }, { k: 'room_id', ph: '!abc123:matrix.org' }],
            signal: [{ k: 'server', ph: 'http://192.168.1.10:8080' }, { k: 'number', secret: true, ph: '+84901234567' }, { k: 'recipients', secret: true, ph: '+84912345678, group.abc…' }],
            ntfy: [{ k: 'server', ph: 'https://ntfy.sh', optional: true }, { k: 'topic', secret: true, ph: 'appmanager-…' }, { k: 'token', secret: true, ph: 'tk_…', optional: true }],
            gotify: [{ k: 'server', ph: 'https://gotify.example.com' }, { k: 'app_token', secret: true, ph: 'A…' }],
            bark: [{ k: 'server', ph: 'https://api.day.app', optional: true }, { k: 'device_key', secret: true, ph: 'xxxxxxxxxxxxxxxxxxxx' }],
            pushover: [{ k: 'app_token', secret: true, ph: 'azGDORePK8gMaC0QOYAMyEEuzJnyUi' }, { k: 'user_key', secret: true, ph: 'uQiRzpo4DXghDmr9QzzfQu27cmVRsG' }],
            pushbullet: [{ k: 'access_token', secret: true, ph: 'o.xxxxxxxx' }],
            email: [{ k: 'host', ph: 'smtp.gmail.com' }, { k: 'security', options: ['starttls', 'ssl', 'none'] }, { k: 'port', ph: '587', optional: true },
                    { k: 'username', ph: 'you@gmail.com', optional: true }, { k: 'password', secret: true, ph: '…', optional: true },
                    { k: 'sender', ph: 'AppManager <you@gmail.com>' }, { k: 'to', ph: 'you@example.com, …' }],
            apprise: [{ k: 'server', ph: 'http://192.168.1.10:8000' }, { k: 'key', secret: true, ph: 'appmanager', optional: true }, { k: 'urls', secret: true, ph: 'whatsapp://…, line://…', optional: true }],
            webhook: [{ k: 'url', secret: true, ph: 'https://example.com/hook' }, { k: 'secret', secret: true, ph: '…', optional: true }],
          }[type] || [];
        },
        notifyGroups() {
          return [
            { id: 'chat', types: ['telegram', 'discord', 'slack', 'teams', 'googlechat', 'mattermost', 'matrix', 'signal'] },
            { id: 'push', types: ['webpush', 'ntfy', 'bark', 'pushover', 'pushbullet', 'gotify'] },
            { id: 'other', types: ['email', 'apprise', 'webhook'] },
          ];
        },
        // Thiết bị nhận được (để người dùng iPhone biết chọn kênh nào)
        notifyPlatforms(t) {
          const all = 'ios,android,windows,macos,linux,web';
          return ({
            telegram: all, discord: all, slack: all, mattermost: all, matrix: all, email: all,
            teams: 'ios,android,windows,macos,web', googlechat: 'ios,android,web', signal: 'ios,android,windows,macos,linux',
            ntfy: 'ios,android,web', bark: 'ios', pushover: 'ios,android,web', pushbullet: 'android,windows,web', gotify: 'android,web',
            apprise: '', webhook: '', webpush: all,
          }[t] || '').split(',').filter(Boolean);
        },
        platformLabel(p) { return { ios: 'iOS', android: 'Android', windows: 'Windows', macos: 'macOS', linux: 'Linux', web: 'Web' }[p] || p; },
        // Biểu tượng nền tảng (SVG 24×24, vẽ đơn giản, màu theo chữ)
        platformIcon(p) {
          return {
            ios: '<path fill="currentColor" d="M16.4 12.7c0-2.4 2-3.5 2.1-3.6-1.1-1.7-2.9-1.9-3.5-1.9-1.5-.2-2.9.9-3.6.9-.8 0-1.9-.9-3.1-.8-1.6 0-3.1.9-3.9 2.4-1.7 2.9-.4 7.1 1.2 9.4.8 1.1 1.7 2.4 3 2.4 1.2-.1 1.7-.8 3.1-.8 1.5 0 1.9.8 3.2.8 1.3 0 2.1-1.2 2.9-2.3.9-1.3 1.3-2.6 1.3-2.7-.1 0-2.6-1-2.7-3.8zM14 5.6c.7-.8 1.1-1.9 1-3-1 0-2.1.7-2.8 1.5-.6.7-1.2 1.8-1 2.9 1.1.1 2.1-.6 2.8-1.4z"/>',
            android: '<g fill="currentColor"><path d="M5 10.5a7 6 0 0 1 14 0z"/><rect x="5" y="11.5" width="14" height="8" rx="1.6"/><rect x="2" y="11.5" width="2.2" height="6" rx="1.1"/><rect x="19.8" y="11.5" width="2.2" height="6" rx="1.1"/><rect x="8" y="18" width="2.4" height="4" rx="1.2"/><rect x="13.6" y="18" width="2.4" height="4" rx="1.2"/></g><g stroke="currentColor" stroke-width="1.4" stroke-linecap="round"><path d="M7.6 4.2l1.6 2.6M16.4 4.2l-1.6 2.6"/></g><circle cx="9.3" cy="8.4" r=".9" fill="#0b1220"/><circle cx="14.7" cy="8.4" r=".9" fill="#0b1220"/>',
            windows: '<path fill="currentColor" d="M3 5.3l7.4-1v7.2H3zM11.4 4.1L21 2.8v8.7h-9.6zM3 12.5h7.4v7.2L3 18.7zM11.4 12.5H21v8.7l-9.6-1.3z"/>',
            macos: '<g fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><rect x="3" y="4" width="18" height="12" rx="1.6"/><path d="M1.5 19.5h21M9 16l-.5 3.5M15 16l.5 3.5"/></g>',
            linux: '<g fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="4" width="19" height="16" rx="2"/><path d="M6.5 9l3 3-3 3M12 15h5"/></g>',
            web: '<g fill="none" stroke="currentColor" stroke-width="1.7"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.6 5.6 3.6 9S14.5 18.4 12 21c-2.5-2.6-3.6-5.6-3.6-9S9.5 5.6 12 3z"/></g>',
          }[p] || '';
        },
        notifyTypeLabel(t) {
          return { telegram: 'Telegram', discord: 'Discord', slack: 'Slack', teams: 'Teams', googlechat: 'Google Chat', mattermost: 'Mattermost',
                   matrix: 'Matrix', signal: 'Signal', ntfy: 'ntfy', gotify: 'Gotify', bark: 'Bark', pushover: 'Pushover', pushbullet: 'Pushbullet',
                   email: 'Email', apprise: 'Apprise', webhook: 'Webhook', webpush: 'Web Push' }[t] || t;
        },
        // Icon vector cho trạng thái (thay ký hiệu chữ / emoji): danger = X, warn = !, ok = ✓, info = i
        // ---- Compose editor (yaml-editor.js draws; these keep the problems and apply fixes) ----
        yamlHtml(text, problems) { return window.AMP_YAML ? window.AMP_YAML.highlight(text, problems) : ''; },
        lintSoon(m, text) {
          // called from x-effect: only touch non-reactive state here, the rest runs later
          const L = (window.__ampLint = window.__ampLint || { timers: {}, seq: {} });
          clearTimeout(L.timers[m]);
          L.timers[m] = setTimeout(() => this._lintNow(m, text), (text || '').trim() ? 450 : 0);
        },
        async _lintNow(m, text) {
          const L = window.__ampLint;
          const seq = (L.seq[m] = (L.seq[m] || 0) + 1);
          if (!(text || '').trim()) { this.yamlLint[m] = []; this.lintState[m] = false; return; }
          try {
            const { res, data } = await this._postJson('/api/compose/lint', { raw_yaml: text });
            if (seq !== L.seq[m] || this[m].rawYaml !== text || !res.ok) return;
            this.yamlLint[m] = data.problems || [];
            this.lintState[m] = true;
          } catch (_) { /* offline: keep the last markers */ }
        },
        _lintFromCheck(m, data) {
          // Validate / Save answered with problems (incl. the line of a docker compose error)
          if (data && Array.isArray(data.problems) && data.problems.length) {
            this.yamlLint[m] = data.problems; this.lintState[m] = true;
          }
        },
        lintCount(m, sev) { return (this.yamlLint[m] || []).filter(p => p.sev === sev).length; },
        lintSummary(m) {
          const e = this.lintCount(m, 'error'), w = this.lintCount(m, 'warning');
          const parts = [];
          if (e) parts.push(e === 1 ? this.t('lintOneError') : this.tf('lintNErrors', { n: e }));
          if (w) parts.push(w === 1 ? this.t('lintOneWarn') : this.tf('lintNWarns', { n: w }));
          return parts.join(' · ');
        },
        lintMsg(p) {
          const key = 'lint_' + p.code;
          const s = this.t(key);
          if (!s || s === key) return p.msg;
          return this.tf(key, p.params || {});
        },
        lintFixLabel(p) {
          if (!p.fix) return '';
          if (p.code === 'tab') return this.t('lintFixTab');
          return this.tf('lintFixTo', { fix: p.fix.text.replace(/^["']|["']$/g, '') });
        },
        lintFixes(m) { return (this.yamlLint[m] || []).filter(p => p.fix); },
        _lintApply(m, fixes) {
          if (!fixes.length) return;
          this[m].rawYaml = window.AMP_YAML.applyFixes(this[m].rawYaml, fixes.map(p => p.fix));
          if (m === 'editModal') this[m].yamlTouched = true;
          const done = new Set(fixes);
          this.yamlLint[m] = this.yamlLint[m].filter(p => !done.has(p));  // until the next check
        },
        lintFix(m, p) { this._lintApply(m, [p]); },
        lintFixAll(m) { this._lintApply(m, this.lintFixes(m)); },
        lintGoto(m, p) {
          const sc = this.$refs['edScroll_' + m], ta = this.$refs['edText_' + m];
          if (!sc || !ta) return;
          const row = sc.querySelector('.code-ed-hl').children[p.line - 1];
          if (row) {
            sc.scrollTo({ top: Math.max(0, row.offsetTop - sc.clientHeight / 3), behavior: 'smooth' });
            row.classList.remove('cl-flash'); void row.offsetWidth; row.classList.add('cl-flash');
          }
          const at = window.AMP_YAML.offsetOf(this[m].rawYaml, p.line, p.col);
          try { ta.focus({ preventScroll: true }); ta.setSelectionRange(at, at + (p.len || 1)); } catch (_) {}
        },

        toneIcon(tone) {
          return {
            danger: '<path d="M6 6l12 12M18 6L6 18"/>',
            warn: '<path d="M12 4v10"/><circle cx="12" cy="19" r="0.6" fill="currentColor"/>',
            ok: '<path d="M4.5 12.5l5 5L19.5 7"/>',
            info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v6"/><circle cx="12" cy="7.6" r="0.5" fill="currentColor"/>',
          }[tone] || '';
        },
        notifyCanEncrypt(t) { return t === 'bark' || t === 'webhook'; },
        genNotifyKey() {
          const abc = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789';
          const rnd = (n) => { const a = new Uint32Array(n); crypto.getRandomValues(a); return [...a].map(x => abc[x % abc.length]).join(''); };
          const c = this.notifyState.edit.config;
          c.enc_key = rnd(32);
          if (this.notifyState.edit.type === 'bark') c.enc_iv = rnd(16);
        },
        notifyIcon(t) { return (window.AMP_NOTIFY_ICONS || {})[t] || { bg: '#475569', svg: '' }; },
        notifyTypeShort(t) {
          return { telegram: 'TG', discord: 'DC', slack: 'SL', teams: 'MT', googlechat: 'GC', mattermost: 'MM', matrix: 'MX', signal: 'SG',
                   ntfy: 'NT', gotify: 'GO', bark: 'BK', pushover: 'PO', pushbullet: 'PB', email: '@', apprise: 'AP', webhook: 'WH', webpush: 'WP' }[t] || '?';
        },
        notifyColor(t) {
          return { telegram: 'bg-sky-500', discord: 'bg-indigo-500', slack: 'bg-fuchsia-700', teams: 'bg-violet-600', googlechat: 'bg-green-600',
                   mattermost: 'bg-blue-700', matrix: 'bg-zinc-700', signal: 'bg-blue-500', ntfy: 'bg-emerald-600', gotify: 'bg-cyan-600',
                   bark: 'bg-orange-500', pushover: 'bg-sky-700', pushbullet: 'bg-teal-600', email: 'bg-rose-600', apprise: 'bg-amber-600',
                   webhook: 'bg-slate-600', webpush: 'bg-violet-600' }[t] || 'bg-slate-600';
        },

        // ---------------- Web Push (0.25) ----------------
        _wpEnv() {
          const w = this.wp, ua = navigator.userAgent || '';
          w.secure = !!window.isSecureContext;
          w.ios = /iPhone|iPad|iPod/.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
          w.standalone = !!(window.matchMedia && window.matchMedia('(display-mode: standalone)').matches) || window.navigator.standalone === true;
          w.supported = w.secure && 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;
          w.perm = ('Notification' in window) ? Notification.permission : 'unsupported';
          if (!w.name) {
            const dev = /iPhone/.test(ua) ? 'iPhone' : /iPad/.test(ua) ? 'iPad' : /Android/.test(ua) ? 'Android' : /Mac OS X/.test(ua) ? 'Mac' : /Windows/.test(ua) ? 'Windows' : /Linux/.test(ua) ? 'Linux' : 'Device';
            const br = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : '';
            w.name = br ? `${dev} · ${br}` : dev;
          }
        },

        async _wpHash(text) {
          const buf = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
          return [...new Uint8Array(buf)].map(b => b.toString(16).padStart(2, '0')).join('').slice(0, 16);
        },

        async loadWebPush() {
          const w = this.wp;
          this._wpEnv();
          try {
            const res = await fetch('/api/notify/webpush');
            if (res.ok) { const d = await res.json(); w.publicKey = d.public_key; w.devices = d.devices || []; }
          } catch (_) {}
          w.thisEp = '';
          if (w.supported) {
            try {
              const reg = await navigator.serviceWorker.getRegistration('/');
              const sub = reg && await reg.pushManager.getSubscription();
              if (sub) w.thisEp = await this._wpHash(sub.endpoint);
            } catch (_) {}
          }
        },

        wpThisDevice() { return this.wp.devices.find(d => d.ep && d.ep === this.wp.thisEp) || null; },

        async enableWebPush() {
          const w = this.wp;
          w.busy = true; w.msg = '';
          try {
            const perm = await Notification.requestPermission();
            w.perm = perm;
            if (perm !== 'granted') throw new Error(this.t('wpDenied'));
            const reg = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
            await navigator.serviceWorker.ready;
            const raw = atob(w.publicKey.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - w.publicKey.length % 4) % 4));
            const key = Uint8Array.from(raw, c => c.charCodeAt(0));
            let sub = await reg.pushManager.getSubscription();
            if (sub && sub.options && sub.options.applicationServerKey) {
              const old = new Uint8Array(sub.options.applicationServerKey);
              if (old.length !== key.length || old.some((v, i) => v !== key[i])) { await sub.unsubscribe(); sub = null; }  // khoá VAPID đã đổi
            }
            sub = sub || await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
            const { res, data } = await this._postJson('/api/notify/webpush/subscribe', { subscription: sub.toJSON(), name: w.name });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            w.ok = true; w.msg = this.t('wpEnabled');
            await this.loadWebPush(); this.loadNotify();
          } catch (err) { w.ok = false; w.msg = err.message || String(err); }
          finally { w.busy = false; }
        },

        async disableWebPushHere() {
          const w = this.wp, mine = this.wpThisDevice();
          w.busy = true; w.msg = '';
          try {
            const reg = await navigator.serviceWorker.getRegistration('/');
            const sub = reg && await reg.pushManager.getSubscription();
            if (sub) await sub.unsubscribe();
            if (mine) await this._postJson('/api/notify/webpush/delete', { id: mine.id });
            w.ok = true; w.msg = this.t('wpDisabled');
            await this.loadWebPush();
          } catch (err) { w.ok = false; w.msg = err.message; }
          finally { w.busy = false; }
        },

        async testWebPush(dev = null) {
          const w = this.wp;
          w.busy = true; w.msg = '';
          try {
            const { res, data } = await this._postJson('/api/notify/webpush/test', { id: dev ? dev.id : '' });
            w.ok = res.ok && data.ok; w.msg = data.message || data.detail || '';
            await this.loadWebPush();
          } catch (err) { w.ok = false; w.msg = err.message; }
          finally { w.busy = false; }
        },

        confirmDeleteWebPush(dev) {
          this.askConfirm({
            tone: 'danger', title: this.t('wpDeleteTitle').replace('{d}', dev.name), message: this.t('wpDeleteMsg'), confirmLabel: this.t('delete'),
            onConfirm: async () => {
              const { res, data } = await this._postJson('/api/notify/webpush/delete', { id: dev.id });
              if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
              this.loadWebPush();
            }
          });
        },

        async loadNotify() {
          const n = this.notifyState;
          n.loading = true;
          try {
            const res = await fetch('/api/notify');
            if (res.ok) {
              const d = await res.json();
              n.channels = d.channels || []; n.events = d.events || []; n.critical = d.critical || [];
              n.settings = { ...n.settings, ...(d.settings || {}) };
              if (!n.channels.length) n.settings.lang = this.lang;  // chưa có kênh: tin nhắn theo ngôn ngữ giao diện
            }
          } catch (_) {}
          finally { n.loading = false; }
        },
        newNotifyChannel() {
          const n = this.notifyState;
          n.msg = '';
          n.edit = { id: '', type: 'telegram', name: '', enabled: true, private: false, events: [...n.events], config: { server: '', security: 'starttls' } };
        },
        editNotifyChannel(ch) {
          this.notifyState.msg = '';
          this.notifyState.edit = JSON.parse(JSON.stringify(ch));
        },
        async saveNotifyChannel(andTest) {
          const n = this.notifyState, e = n.edit;
          n.busy = true; n.msg = '';
          try {
            const payload = { ...e, name: e.name || this.notifyTypeLabel(e.type), ui_lang: this.lang };
            const { res, data } = await this._postJson('/api/notify/channels', payload);
            if (!res.ok) throw new Error(data.detail || 'Failed');
            n.edit = null;
            await this.loadNotify();
            n.ok = true; n.msg = this.t('notifySavedMsg');
            if (andTest) await this.testNotifyChannel({ id: data.id });
          } catch (err) { n.ok = false; n.msg = err.message; }
          finally { n.busy = false; }
        },
        async testNotifyChannel(ch) {
          const n = this.notifyState;
          n.testing = ch.id;
          try {
            const { data } = await this._postJson('/api/notify/test', { id: ch.id });
            n.ok = !!data.ok; n.msg = data.ok ? this.t('notifyTestOk') : this.t('notifyTestFail') + ' ' + (data.detail || data.detail || '');
            await this.loadNotify();
          } catch (err) { n.ok = false; n.msg = err.message; }
          finally { n.testing = ''; }
        },
        async toggleNotifyChannel(ch, on) {
          await this._postJson('/api/notify/channels', { ...ch, enabled: on });
          await this.loadNotify();
        },
        deleteNotifyChannel(ch) {
          this.askConfirm({
            tone: 'danger', title: this.t('notifyDeleteTitle').replace('{n}', ch.name), message: this.t('notifyDeleteMsg'),
            confirmLabel: this.t('delete'),
            onConfirm: async () => { await this._postJson('/api/notify/channels/delete', { id: ch.id }); await this.loadNotify(); }
          });
        },
        async saveNotifySettings() {
          const { res, data } = await this._postJson('/api/notify/settings', this.notifyState.settings);
          if (res.ok) { this.notifyState.settings = data.settings; this.showToast(this.t('notifySavedMsg')); }
        },

        // ---------------- Nguồn cập nhật & giới hạn API ----------------
        async loadApiStatus() {
          const a = this.apiStatus;
          a.loading = true;
          try {
            const res = await fetch('/api/system/api-status');
            if (res.ok) { const d = await res.json(); a.sources = d.sources || []; a.logins = d.logins || []; }
          } catch (_) {}
          finally { a.loading = false; }
        },

        apiTime(ts) {
          if (!ts) return '';
          return new Date(ts * 1000).toLocaleTimeString(this.locale(), { hour: '2-digit', minute: '2-digit' });
        },

        async saveRegistryLogin() {
          const a = this.apiStatus, f = a.form;
          const registry = f.registry === 'other' ? f.custom.trim() : f.registry;
          a.busy = true; a.msg = '';
          try {
            const { res, data } = await this._postJson('/api/system/registry-logins', { registry, username: f.username, token: f.token });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            a.ok = true; a.msg = `${registry}: ${data.message || 'OK'}`;
            f.username = ''; f.token = ''; f.custom = '';
            await this.loadApiStatus();
          } catch (err) { a.ok = false; a.msg = err.message; }
          finally { a.busy = false; }
        },

        confirmDeleteLogin(lg) {
          this.askConfirm({
            tone: 'danger', title: this.t('loginDeleteTitle').replace('{r}', lg.registry),
            message: this.t('loginDeleteMsg'), confirmLabel: this.t('delete'),
            onConfirm: async () => {
              await this._postJson('/api/system/registry-logins/delete', { registry: lg.registry });
              await this.loadApiStatus();
            }
          });
        },

        async resumeSource(src) {
          await this._postJson('/api/system/api-status/resume', { source: src.source });
          await this.loadApiStatus();
        },

        async clearApiCache() {
          const { data } = await this._postJson('/api/system/api-cache/clear', {});
          this.showToast(this.t('apiCacheCleared').replace('{n}', data.cleared ?? 0));
          await this.loadApiStatus();
        },

        // Cài đặt chung chỉnh như bản nháp: thanh dưới cùng "N thay đổi · Huỷ · Lưu" (kiểu Cài đặt iOS)
        _settingsPayload(f = this.settingsForm) {
          return {
            check_interval_hours: Math.max(1, Math.min(168, parseInt(f.check_interval_hours, 10) || 6)),
            auto_update_enabled: !!f.auto_update_enabled,
            auto_update_time: f.auto_update_time || '03:30',
            prune_old_images: !!f.prune_old_images,
            auto_rollback: !!f.auto_rollback,
            health_wait_seconds: Math.max(10, Math.min(120, parseInt(f.health_wait_seconds, 10) || 25)),
            auto_prune_enabled: !!f.auto_prune_enabled,
            auto_prune_freq: f.auto_prune_freq || 'weekly',
            auto_prune_weekday: Number.isInteger(f.auto_prune_weekday) ? f.auto_prune_weekday : 6,
            auto_prune_time: f.auto_prune_time || '04:00',
            auto_prune_images: f.auto_prune_images || 'dangling',
            auto_prune_cache: !!f.auto_prune_cache,
            backup_before_update: !!f.backup_before_update,
            backup_max_mb: Math.max(50, Math.min(102400, parseInt(f.backup_max_mb, 10) || 2048)),
            backup_file_max_mb: Math.max(1, Math.min(10240, parseInt(f.backup_file_max_mb, 10) || 50)),
            backup_keep: Math.max(1, Math.min(20, parseInt(f.backup_keep, 10) || 3))
          };
        },
        _snapSettings() { this.settingsBase = JSON.parse(JSON.stringify(this.settingsForm)); },
        settingsChanges() { return this.serverSettingsChanges() + this.uiChanges(); },
        serverSettingsChanges() {
          if (!this.settingsBase) return 0;
          const now = this._settingsPayload(), base = this._settingsPayload(this.settingsBase);
          return Object.keys(now).filter(k => now[k] !== base[k]).length + ((this.settingsForm.github_token || '').trim() ? 1 : 0);
        },
        discardSettings() {
          if (this.settingsBase) this.settingsForm = JSON.parse(JSON.stringify(this.settingsBase));
          if (this.uiBase) { this.ui = { ...this.uiBase }; this.applyUi(); }
        },
        async saveSettings() {
          if (this.uiChanges()) {
            try { localStorage.setItem('amp_ui', JSON.stringify(this.ui)); } catch (_) {}
            this.uiBase = { ...this.ui };
            if (!this.serverSettingsChanges()) { this.showToast(this.t('appearanceSavedToast')); return; }
          }
          const f = this.settingsForm;
          const payload = this._settingsPayload();
          if ((f.github_token || '').trim()) payload.github_token = f.github_token.trim();
          try {
            const { res, data } = await this._postJson('/api/settings', payload);
            if (!res.ok) throw new Error(data.detail || 'Failed to save settings');
            this.settingsForm = { ...data.settings, github_token: '' };
            this._snapSettings();
            this.showToast(this.t('settingsSavedToast'));
          } catch (err) { this.showToast(err.message); }
        },

        // ---------------- Security: 2FA, password, activity log ----------------
        async loadSecurity() {
          this.security.loading = true;
          try {
            const res = await fetch('/api/auth/security');
            if (res.status === 401) { window.location.href = '/login'; return; }
            const data = await res.json();
            this.security.totp_enabled = !!data.totp_enabled;
            this.security.backup_codes_left = data.backup_codes_left || 0;
          } catch (err) { this.showToast(err.message); }
          finally { this.security.loading = false; }
          if (this.isAdmin()) { this.loadAudit(); if (!this.usersState.list.length) this.loadUsers(); }
        },

        async start2fa() {
          this.security.busy = true;
          try {
            const { res, data } = await this._postJson('/api/auth/2fa/setup', {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.security.setup = data;
            this.security.code = '';
          } catch (err) { this.showToast(err.message); }
          finally { this.security.busy = false; }
        },

        async enable2fa() {
          this.security.busy = true;
          try {
            const { res, data } = await this._postJson('/api/auth/2fa/enable', { code: this.security.code });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.security.backupCodes = data.backup_codes || [];
            this.security.setup = null;
            this.security.code = '';
            await this.loadSecurity();
            this.showToast(this.t('tfaEnabledToast'));
          } catch (err) { this.showToast(err.message); }
          finally { this.security.busy = false; }
        },

        async disable2fa() {
          this.security.busy = true;
          try {
            const { res, data } = await this._postJson('/api/auth/2fa/disable', { password: this.security.disablePw, code: this.security.disableCode });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.security.disablePw = ''; this.security.disableCode = ''; this.security.backupCodes = [];
            await this.loadSecurity();
            this.showToast(this.t('tfaDisabledToast'));
          } catch (err) { this.showToast(err.message); }
          finally { this.security.busy = false; }
        },

        async regenBackupCodes() {
          this.security.busy = true;
          try {
            const { res, data } = await this._postJson('/api/auth/2fa/backup-codes', { code: this.security.regenCode });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.security.backupCodes = data.backup_codes || [];
            this.security.regenCode = '';
            await this.loadSecurity();
          } catch (err) { this.showToast(err.message); }
          finally { this.security.busy = false; }
        },

        copyText(text) {
          // navigator.clipboard chỉ có trên HTTPS / localhost; truy cập bằng http://IP trong mạng nhà -> dùng cách cũ
          const fallback = () => {
            const ta = document.createElement('textarea');
            ta.value = text; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.opacity = '0';
            document.body.appendChild(ta); ta.select(); ta.setSelectionRange(0, text.length);
            let ok = false; try { ok = document.execCommand('copy'); } catch (_) {}
            ta.remove();
            this.showToast(ok ? this.t('copied') : this.t('copyManual'));
          };
          if (navigator.clipboard && window.isSecureContext) {
            navigator.clipboard.writeText(text).then(() => this.showToast(this.t('copied')), fallback);
          } else fallback();
        },

        async changePassword() {
          const f = this.pwForm;
          if (f.next !== f.confirm) { this.showToast(this.t('pwMismatch')); return; }
          if ((f.next || '').length < 8) { this.showToast(this.t('pwTooShort')); return; }
          f.busy = true;
          try {
            const { res, data } = await this._postJson('/api/auth/password', { current_password: f.current, new_password: f.next });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.pwForm = { current: '', next: '', confirm: '', busy: false };
            this.showToast(this.t('pwChanged'));
            this.loadAudit();
          } catch (err) { this.showToast(err.message); }
          finally { this.pwForm.busy = false; }
        },

        async loadAudit() {
          try {
            if (!this.isAdmin()) return;
            const q = this.auditUser ? `&user=${encodeURIComponent(this.auditUser)}` : '';
            const res = await fetch('/api/audit?limit=150' + q);
            if (!res.ok) return;
            const data = await res.json();
            this.auditItems = data.items || [];
          } catch (_) {}
        },

        formatTs(epoch) {
          if (!epoch) return '';
          return new Date(epoch * 1000).toLocaleString(this.locale(), { dateStyle: 'short', timeStyle: 'short' });
        },

        utcToLocal(ts) {
          if (!ts) return '';
          const d = new Date(String(ts).replace(' ', 'T') + (String(ts).endsWith('Z') ? '' : 'Z'));
          return isNaN(d) ? ts : d.toLocaleString(this.locale(), { dateStyle: 'short', timeStyle: 'short' });
        },

        actionLabel(a) {
          const key = 'act_' + a;
          const v = this.t(key);
          return v === key ? a : v;
        },

        // ---------------- App data backups ----------------
        async loadBackups() {
          this.backupsState.loading = true;
          try {
            const res = await fetch('/api/backups');
            if (res.ok) this.backupsState.items = (await res.json()).items || [];
          } catch (_) {}
          finally { this.backupsState.loading = false; }
        },

        confirmRestoreBackup(b) {
          this.askConfirm({
            tone: 'danger', title: this.t('restoreBackupTitle'),
            message: `${b.app} • ${b.file} — ${this.t('restoreBackupMsg')}`,
            confirmLabel: this.t('restore'), onConfirm: () => this.restoreBackup(b)
          });
        },

        // Nút Khôi phục trên thẻ app: chọn bản muốn khôi phục (mặc định bản mới nhất)
        confirmRestoreApp(app) {
          const items = app.backups?.length ? app.backups : (app.latest_backup ? [app.latest_backup] : []);
          if (!items.length) return;
          this.restorePicker = { open: true, app, items, selected: items[0].file, server: null };
        },

        // Máy phụ (0.21): lấy danh sách bản sao lưu của app trên máy đó rồi mở cùng cửa sổ chọn bản
        async confirmRemoteRestore(app) {
          const s = this.currentServerOf(app), r = this.remote;
          r.busy = this.rkey(app);
          try {
            const res = await fetch(`/api/servers/${s.id}/backups?app_name=${encodeURIComponent(app.name)}`);
            const data = await res.json().catch(() => ({}));
            if (!res.ok) throw new Error(data.detail || 'Failed');
            const items = data.items || [];
            if (!items.length) { this.showToast(this.t('svNoBackups').replace('{app}', app.title)); return; }
            this.restorePicker = { open: true, app, items, selected: items[0].file, server: s };
          } catch (err) { this.showToast(err.message); }
          finally { r.busy = ''; }
        },

        runRestorePicker() {
          const p = this.restorePicker;
          const b = p.items.find(x => x.file === p.selected) || p.items[0];
          p.open = false;
          if (b) this.restoreBackup(b, p.server);
        },

        // Khôi phục có cửa sổ tiến trình: vòng + các bước (dừng → file → image → chạy lại) và log đầy đủ.
        async restoreBackup(b, server = null) {
          const app = server ? this.restorePicker.app : this.apps.find(a => a.name === b.app);
          if (this.restoreRun.timer) clearInterval(this.restoreRun.timer);
          const runId = Date.now();
          this.restoreRun = {
            open: true, running: true, title: (server ? server.name + ' · ' : '') + (app?.title || b.app),
            version: b.version || '', icon: app?.icon || '', run: app?.manage === 'run',
            status: '', message: '', log: [], elapsed: 0, timer: null, showLog: false, shown: 0, tick: 0, runId,
          };
          this.restoreRun.timer = setInterval(() => { this.restoreRun.elapsed += 1; this.restoreRun.tick++; }, 1000);
          this._rstAnimate();
          this.backupsState.busyFile = b.file;
          try {
            const url = server ? `/api/servers/${server.id}/backups/restore` : '/api/backups/restore';
            const { res, data } = await this._postJson(url, { app: b.app, file: b.file });
            if (this.restoreRun.runId !== runId) return;
            this.restoreRun.log = data.log || [];
            this.restoreRun.logAt = Date.now();
            this.restoreRun.tick++;
            if (this.restoreRun.showLog) this._scrollRef('restoreLogBox');
            const marks = this._rstMarks((data.log || []).join('\n'));
            const wait = Math.min(3200, Math.max(750, Math.max(1, marks.length) * 550));
            await new Promise(r => setTimeout(r, wait));
            if (this.restoreRun.runId !== runId) return;
            if (!res.ok) {
              this.restoreRun.status = 'error';
              this.restoreRun.message = data.detail || 'Restore failed';
            } else {
              this.restoreRun.status = data.warning ? 'warning' : 'success';
              this.restoreRun.message = data.warning || data.message || 'OK';
            }
            if (server) this.reloadRemote(); else this.loadApps();
            if (this.settingsModal.open) this.loadBackups();
          } catch (err) {
            if (this.restoreRun.runId !== runId) return;
            this.restoreRun.status = 'error';
            this.restoreRun.message = err.message;
          } finally {
            if (this.restoreRun.runId === runId) {
              clearInterval(this.restoreRun.timer);
              this.restoreRun.timer = null;
              this.restoreRun.running = false;
              this.restoreRun.tick++;
              this.backupsState.busyFile = '';
            }
          }
        },

        // Dòng log của Python và Go cùng câu chữ. Gom thành các mốc: dừng → file → image → chạy lại.
        _rstMarks(logText) {
          const marks = [];
          const push = (stage, pct, line) => {
            const clean = line.replace(/^==>\s*/, '').replace(/^\$\s*/, '$ ');
            const last = marks[marks.length - 1];
            if (last && last.stage === stage) { last.pct = Math.max(last.pct, pct); last.line = clean; }
            else marks.push({ stage, pct, line: clean });
          };
          for (const raw of String(logText || '').split('\n')) {
            const line = raw.trim();
            if (!line || /^[-=\s]*$/.test(line)) continue;
            let stage = '', pct = 0;
            if (/Stopping container/.test(line)) { stage = 'stop'; pct = 18; }
            if (/Restoring config files|Backup contains image/.test(line)) { stage = 'files'; pct = 36; }
            if (/Config files restored/.test(line)) { stage = 'files'; pct = 50; }
            if (/^Pulling |^Tagged |^Image |docker-compose\.yml|already match|settings differ|Previous image|recreating with/.test(line)) { stage = 'image'; pct = 68; }
            if (/^\$ docker compose |^Starting container|^Container recreated/.test(line)) { stage = 'start'; pct = 88; }
            if (stage) push(stage, pct, line);
          }
          return marks;
        },
        // Bước khôi phục: lúc đang chờ thì nhích theo thời gian; khi có log thì phát lại từng mốc, không nhảy tới bước cuối.
        rstProg() {
          const m = this.restoreRun;
          void m.tick;
          const log = (m.log || []).join('\n');
          let stage = 'stop', pct = 8, detail = '';
          if (!log) {
            const el = m.elapsed || 0;
            if (el < 2) { stage = 'stop'; pct = 8 + el * 6; }
            else if (el < 8) { stage = 'files'; pct = 24 + (el - 2) * 3.5; }
            else if (el < 16) { stage = 'image'; pct = 48 + (el - 8) * 2; }
            else { stage = 'start'; pct = Math.min(90, 68 + (el - 16)); }
          } else {
            const marks = this._rstMarks(log);
            const final = marks.length ? marks[marks.length - 1] : { stage: 'files', pct: 40, line: '' };
            if (m.running && m.logAt) {
              const since = (Date.now() - m.logAt) / 1000;
              const i = Math.min(Math.max(0, marks.length - 1), Math.floor(since / 0.55));
              const cur = marks.length ? marks[i] : final;
              stage = cur.stage; pct = cur.pct; detail = cur.line || '';
            } else {
              stage = final.stage; pct = final.pct; detail = final.line || '';
            }
          }
          let outcome = '';
          if (!m.running && m.status) {
            outcome = m.status === 'error' ? 'failed' : m.status === 'warning' ? 'warn' : 'success';
            if (outcome !== 'failed') stage = 'done';
            pct = 100;
          }
          if (!detail) {
            const lines = (m.log || []).map(l => String(l).trim()).filter(l => l && !/^[-=\s]*$/.test(l));
            detail = (lines[lines.length - 1] || '').replace(/^==>\s*/, '').replace(/^\$\s*/, '$ ');
          }
          if (detail.length > 140) detail = detail.slice(0, 137) + '…';
          const order = ['stop', 'files', 'image', 'start', 'done'];
          const idx = { stop: 0, files: 1, image: 2, start: 3, done: 4 }[stage] ?? 0;
          return { stage, pct: Math.min(100, pct), idx, order, outcome, detail,
                   failedAt: outcome === 'failed' ? idx : -1 };
        },
        _rstAnimate() {
          const run = this.restoreRun.runId;
          this.restoreRun.shown = 0;
          let last = performance.now();
          const frame = (now) => {
            const m = this.restoreRun;
            if (!m || m.runId !== run) return;
            let elapsed = Math.max(0, (now - last) / 1000);
            last = now;
            const hidden = document.hidden;
            let p = null;
            const step = (dt) => {
              p = this.rstProg();
              if (p.stage !== m._visStage) { m._visStage = p.stage; m.tick++; }
              const target = p.outcome ? 100 : p.pct;
              let v = m.shown;
              if (v < target) v += Math.min(target - v, Math.max(5, Math.min(42, (target - v) * 2.2)) * dt);
              else if (!p.outcome) {
                const soft = Math.min(92, target + 7);
                if (v < soft) v += (soft - v) * 0.1 * dt;
              }
              if (v !== m.shown) m.shown = v;
            };
            if (!hidden) step(Math.min(0.1, elapsed));
            else {
              if (elapsed > 2) elapsed = 2;
              while (elapsed > 0.0001) {
                const dt = Math.min(0.1, elapsed);
                elapsed -= dt;
                step(dt);
              }
            }
            if (p && p.outcome && m.shown >= 99.6) { m.shown = 100; return; }
            if (hidden) setTimeout(() => requestAnimationFrame(frame), 500);
            else requestAnimationFrame(frame);
          };
          requestAnimationFrame(frame);
        },
        rstStepState(i) {
          const p = this.rstProg();
          if (p.outcome === 'success' || p.outcome === 'warn') return 'done';
          if (p.failedAt === i) return 'failed';
          if (i < p.idx) return 'done';
          if (i === p.idx) return p.outcome ? 'pending' : 'active';
          return 'pending';
        },
        rstStageText() {
          const p = this.rstProg();
          if (p.outcome) return this.t('rst_out_' + p.outcome);
          return this.t('rst_st_' + p.stage);
        },

        confirmDeleteBackup(b) {
          this.askConfirm({
            tone: 'danger', title: this.t('deleteBackupTitle'), message: `${b.app} • ${b.file}`,
            confirmLabel: this.t('delete'), onConfirm: () => this.deleteBackup(b)
          });
        },

        async deleteBackup(b) {
          try {
            const { res, data } = await this._postJson('/api/backups/delete', { app: b.app, file: b.file });
            if (!res.ok) throw new Error(data.detail || 'Delete failed');
            await this.loadBackups();
          } catch (err) { this.showToast(err.message); }
        },

        // ---------------- Resource history (24h charts) ----------------
        async toggleHistory(name) {
          const key = name || '__total__';
          if (key === '__total__') this.histTotalOpen = !this.histTotalOpen;
          else this.histOpen = { ...this.histOpen, [key]: !this.histOpen[key] };
          const open = key === '__total__' ? this.histTotalOpen : this.histOpen[key];
          if (!open) return;
          try {
            const res = await fetch(`/api/system/history?hours=24&container=${encodeURIComponent(name || '')}`);
            if (!res.ok) return;
            const data = await res.json();
            this.histData = { ...this.histData, [key]: data.points || [] };
          } catch (_) {}
        },

        sparkPoints(points, field, w = 300, h = 56) {
          if (!points || points.length < 2) return '';
          const vals = points.map(p => Number(p[field]) || 0);
          const t0 = points[0].ts, t1 = points[points.length - 1].ts || t0 + 1;
          const max = Math.max(...vals, field === 'cpu_pct' ? 5 : 1);
          return points.map((p, i) => {
            const x = ((p.ts - t0) / Math.max(1, t1 - t0)) * w;
            const y = h - 2 - (vals[i] / max) * (h - 6);
            return `${x.toFixed(1)},${y.toFixed(1)}`;
          }).join(' ');
        },

        histStats(points, field) {
          if (!points || !points.length) return { avg: 0, max: 0 };
          const vals = points.map(p => Number(p[field]) || 0);
          return { avg: vals.reduce((a, b) => a + b, 0) / vals.length, max: Math.max(...vals) };
        },

        async logout() {
          try { await fetch('/api/auth/logout', { method: 'POST' }); } catch (_) {}
          window.location.href = '/login';
        }
  };
});
