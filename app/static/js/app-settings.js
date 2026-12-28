/* AppManager Pro — phần app-settings.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // ---------------- Task Manager (WebSocket /ws/task-manager) ----------------
        get taskRows() {
          const rows = (this.taskModal.data && this.taskModal.data.tasks) || [];
          const by = this.taskSort;
          return [...rows].sort((a, b) => {
            const run = (b.status === 'running') - (a.status === 'running');
            if (run) return run;
            if (by === 'name') return (a.title || '').localeCompare(b.title || '');
            if (by === 'mem') return b.mem_bytes - a.mem_bytes;
            return b.cpu_pct - a.cpu_pct || b.mem_bytes - a.mem_bytes;
          });
        },

        formatBytesJs(n) {
          let v = Math.max(0, Number(n) || 0);
          const u = ['B', 'KB', 'MB', 'GB', 'TB'];
          let i = 0;
          while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
          return i === 0 ? `${Math.round(v)} B` : `${v.toFixed(2)} ${u[i]}`;
        },

        // Ước tính dung lượng sẽ giải phóng theo các mục đang chọn (-1 = chưa chọn mục nào)
        get pruneEstimateBytes() {
          const d = this.storageState.data, o = this.pruneOpts;
          if (!d) return -1;
          if (!o.prune_images && !o.prune_build_cache && !o.prune_containers && !o.prune_volumes) return -1;
          let sum = 0;
          if (o.prune_images) sum += o.all_unused_images ? d.images.unused_bytes : d.images.dangling_bytes;
          if (o.prune_build_cache) sum += d.build_cache.reclaimable_bytes;
          if (o.prune_containers) sum += d.containers.reclaimable_bytes;
          if (o.prune_volumes) sum += d.volumes.reclaimable_bytes;
          return sum;
        },

        // Thanh phân bổ dung lượng thu hồi
        get storageSegments() {
          const d = this.storageState.data;
          if (!d) return [];
          const parts = [
            { key: 'img', label: 'segImages', bytes: d.images.unused_bytes, text: d.images.unused_size, cls: 'bg-sky-400' },
            { key: 'cache', label: 'segCache', bytes: d.build_cache.reclaimable_bytes, text: d.build_cache.reclaimable_size, cls: 'bg-violet-400' },
            { key: 'cnt', label: 'segContainers', bytes: d.containers.reclaimable_bytes, text: d.containers.reclaimable_size, cls: 'bg-amber-400' },
            { key: 'vol', label: 'segVolumes', bytes: d.volumes.reclaimable_bytes, text: d.volumes.reclaimable_size, cls: 'bg-rose-400' },
          ];
          const total = parts.reduce((a, p) => a + p.bytes, 0) || 1;
          return parts.map(p => ({ ...p, pct: Math.round((p.bytes / total) * 1000) / 10 }));
        },

        confirmKill(app) {
          this.askConfirm({
            tone: 'danger', title: this.t('confirmKillTitle'),
            message: `"${app.title}" ${this.t('confirmKillMsg')}`,
            confirmLabel: this.t('kill'), onConfirm: () => this.runAction(app, 'kill')
          });
        },

        openTaskManager() {
          if (this.taskModal.ws) { try { this.taskModal.ws.close(); } catch (_) {} }
          const ws = new WebSocket(this.wsUrl('/ws/task-manager'));
          this.taskModal = { open: true, connected: false, data: null, ws };
          ws.onmessage = (event) => {
            if (this.taskModal.ws !== ws) return;
            try { this.taskModal.data = JSON.parse(event.data); this.taskModal.connected = true; } catch (_) {}
          };
          ws.onclose = (event) => {
            if (this.taskModal.ws !== ws) return;
            this.taskModal.connected = false;
            if (event.code === 4401) window.location.href = '/login';
          };
        },

        closeTaskManager() {
          if (this.taskModal.ws) { try { this.taskModal.ws.close(); } catch (_) {} }
          this.taskModal = { open: false, connected: false, data: null, ws: null };
        },

        // ---------------- Settings ----------------
        async openSettings() {
          this.settingsModal = { open: true, tab: 'home' };
          this.uiBase = { ...this.ui };
          this._homeScroll = 0; this._scrollSettings(0);
          if (this.isAdmin()) { this.refreshDataStatus(); this.loadUsers(); this.loadSso(); }
          try {
            const res = await fetch('/api/settings');
            if (res.status === 401) { window.location.href = '/login'; return; }
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed to load settings');
            this.settingsForm = { ...data.settings, github_token: '' };
            this._snapSettings();
            this.updateHistory = data.history || [];
          } catch (err) { this.showToast(err.message); }
          if (this.isAdmin()) { this.loadApiStatus(); this.loadNotify(); this.loadTokens(); this.loadConfigBackup(); }
          // tóm tắt trên trang đầu (2FA bật / tắt)
          fetch('/api/auth/security').then(r => r.ok ? r.json() : null).then(d => { if (d) this.security.totp_enabled = !!d.totp_enabled; }).catch(() => {});
        },

        // Trang con mở ở ĐẦU trang (dùng chung thanh cuộn với trang đầu); quay lại thì về đúng chỗ đang xem ở trang đầu
        _homeScroll: 0,
        _scrollSettings(y) { this.$nextTick(() => { const el = this.$refs.settingsScroll; if (el) el.scrollTop = y; }); },
        settingsBack() { this.settingsModal.tab = 'home'; this._scrollSettings(this._homeScroll); },
        // Hai bước (tạo rồi bấm sao chép): Safari chỉ cho sao chép ngay trong lần chạm, không cho sau khi chờ mạng
        async loadDiagnostics() {
          this.diag.busy = true;
          try {
            const res = await fetch('/api/config/diagnostics');
            const text = await res.text();
            if (!res.ok) throw new Error(text.slice(0, 200) || 'Failed');
            this.diag.text = text;
          } catch (err) { this.showToast(err.message); }
          finally { this.diag.busy = false; }
        },
        displayInfo() {
          const h = document.documentElement;
          let sat = '?', pad = '?';
          try {
            const pr = document.createElement('div'); pr.style.cssText = 'position:fixed;visibility:hidden;padding-top:env(safe-area-inset-top)';
            document.body.appendChild(pr); sat = getComputedStyle(pr).paddingTop; pr.remove();
            pad = getComputedStyle(document.querySelector('.glass-header')).paddingTop;
          } catch (_) {}
          const pwa = h.classList.contains('pwa') || (window.matchMedia && matchMedia('(display-mode: standalone)').matches);
          const bar = document.querySelector('meta[name="apple-mobile-web-app-status-bar-style"]')?.content || '?';
          return `${pwa ? 'PWA' : 'Browser'} · bar ${bar} · safe-area ${sat} · header ${pad} · ${Math.round(innerHeight)}/${screen.height}px · build ${document.querySelector('meta[name="amp-build"]')?.content || '?'}`;
        },
        openSettingsSection(tab) {
          if (this.settingsModal.tab === 'home') this._homeScroll = this.$refs.settingsScroll?.scrollTop || 0;
          this.settingsModal.tab = tab;
          this.diag.text = '';
          this._scrollSettings(0);
          if (tab === 'storage') { this.loadStorage(); this.loadBackups(); this.refreshDataStatus(); }
          else if (tab === 'notify') { this.loadNotify(); this.loadWebPush(); }
          else if (tab === 'security') this.loadSecurity();
          else if (tab === 'tokens') this.loadTokens();
          else if (tab === 'servers') this.loadServers(true);
          else if (tab === 'users') this.loadUsers();
          else if (tab === 'sso') this.loadSso();
          else if (tab === 'homeos') this.loadHomeosLink();
          else if (tab === 'config') this.loadConfigBackup();
          else if (tab === 'cache' && this.isAdmin()) this.loadCaches();
          else if (tab === 'vuln') this.loadVulns();
          else if (tab === 'about') this.loadAbout();
        },
        async loadAbout() {
          try {
            const res = await fetch('/api/about');
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.about = data;
          } catch (err) { this.showToast(err.message); }
        },
        aboutDur(sec) {
          sec = Math.max(0, Math.floor(Number(sec) || 0));
          const d = Math.floor(sec / 86400);
          const h = Math.floor((sec % 86400) / 3600);
          const parts = [];
          if (d) parts.push(`${d} ${this.t(d === 1 ? 'aboutDay' : 'aboutDays')}`);
          if (h || !d) parts.push(`${h} ${this.t(h === 1 ? 'aboutHour' : 'aboutHours')}`);
          return parts.join(' ');
        },
        aboutRuntimeLabel() { return this.t(this.about.runtime === 'python' ? 'aboutRuntimePy' : 'aboutRuntimeGo'); },
        aboutCreditsText() { return this.t(this.about.runtime === 'go' ? 'aboutCreditsGo' : 'aboutCredits'); },

        // ---------------- Nhiều máy chủ (0.18) ----------------
        async loadServers(withStatus = false) {
          const v = this.srv;
          try {
            const res = await fetch('/api/servers');
            if (!res.ok) return;
            v.list = (await res.json()).servers || []; v.loaded = true;
            if (withStatus && v.list.length) this.refreshServerStatus();
          } catch (_) {}
        },

        async refreshServerStatus() {
          const v = this.srv;
          if (v.statusBusy) return;
          v.statusBusy = true;
          try {
            const res = await fetch('/api/servers/status');
            if (res.ok) v.list = (await res.json()).servers || v.list;
          } catch (_) {}
          finally { v.statusBusy = false; }
        },

        serverStatusText(s) {
          const st = s.status || {};
          if (!st.checked) return this.t('svChecking');
          if (!st.ok) return st.error || this.t('svOffline');
          const a = st.apps || {};
          return [`v${st.version}`, this.t('svApps').replace('{n}', a.total ?? 0),
                  a.updates ? this.t('svUpdates').replace('{n}', a.updates) : '', st.latency_ms != null ? `${st.latency_ms} ms` : ''].filter(Boolean).join(' · ');
        },

        openServerForm(s = null) {
          Object.assign(this.srv, { test: null, error: '', busy: false });
          this.srv.form = s ? { open: true, id: s.id, name: s.name, url: s.url, token: '', verify_tls: s.verify_tls }
                            : { open: true, id: '', name: '', url: '', token: '', verify_tls: true };
        },

        async testServerForm() {
          const v = this.srv;
          v.busy = true; v.error = ''; v.test = null;
          try {
            const { res, data } = await this._postJson('/api/servers/test', v.form);
            if (!res.ok) throw new Error(data.detail || 'Failed');
            v.test = data;
          } catch (err) { v.error = err.message; }
          finally { v.busy = false; }
        },

        async saveServerForm() {
          const v = this.srv;
          v.busy = true; v.error = '';
          try {
            const { res, data } = await this._postJson('/api/servers', v.form);
            if (!res.ok) throw new Error(data.detail || 'Failed');
            v.form.open = false;
            this.showToast(data.status?.ok ? this.t('svSaved') : this.t('svSavedOffline'));
            await this.loadServers();
          } catch (err) { v.error = err.message; }
          finally { v.busy = false; }
        },

        confirmDeleteServer(s) {
          this.askConfirm({
            tone: 'danger', title: this.t('svDeleteTitle'), message: `${s.name} (${s.url}) — ${this.t('svDeleteMsg')}`,
            confirmLabel: this.t('svDelete'),
            onConfirm: async () => {
              const { res, data } = await this._postJson('/api/servers/delete', { id: s.id });
              if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
              if (this.remote.id === s.id || (this.remote.id === '*' && this.srv.list.length <= 1)) this.selectServer('');
              this.loadServers();
            }
          });
        },

        currentServer() { return this.srv.list.find(x => x.id === this.remote.id) || null; },
        // Máy của một app trên thẻ (danh sách gộp mọi máy có trường _server; trang một máy thì là máy đang chọn)
        currentServerOf(app) { return (app && app._server && this.srv.list.find(x => x.id === app._server)) || this.currentServer(); },

        selectServer(id) {
          this.remote.id = id; this.remote.data = null; this.remote.error = '';
          if (id) { this.settingsModal.open = false; this.reloadRemote(); window.scrollTo(0, 0); }
          else this.loadApps();
        },

        reloadRemote() { return this.remote.id === '*' ? this.loadAllServersApps() : this.loadRemoteApps(); },

        // 0.21: gộp app của máy này + mọi máy phụ vào một danh sách (máy không trả lời -> báo lỗi riêng, máy khác vẫn hiện)
        async loadAllServersApps() {
          const r = this.remote;
          r.loading = true; r.error = '';
          try {
            const remotes = Promise.all(this.srv.list.map(async sv => {
              try {
                const res = await fetch(`/api/servers/${sv.id}/apps`);
                const d = await res.json().catch(() => ({}));
                if (!res.ok) throw new Error(d.detail || 'Failed');
                sv.status = { ...(sv.status || {}), ok: true, checked: Math.floor(Date.now() / 1000), apps: d.summary || {} };
                return { sv, apps: d.apps || [] };
              } catch (err) {
                sv.status = { ...(sv.status || {}), ok: false, checked: Math.floor(Date.now() / 1000), error: err.message };
                return { sv, apps: [], error: err.message };
              }
            }));
            await this.loadApps();
            const results = await remotes;
            if (r.id !== '*') return;
            const remoteApps = [];
            for (const x of results) for (const a of x.apps) remoteApps.push({ ...a, _server: x.sv.id, _serverName: x.sv.name });
            r.data = { apps: remoteApps, summary: {}, errors: results.filter(x => x.error).map(x => ({ name: x.sv.name, error: x.error })), servers: results.length + 1 };
            this._mergeLocal();
          } catch (err) { if (r.id === '*') r.error = err.message; }
          finally { if (r.id === '*') r.loading = false; }
        },

        // Thẻ app hiển thị ở chế độ máy phụ / gộp mọi máy (gộp: lọc theo ô tìm — tên app, image, tên máy)
        remoteApps() {
          const r = this.remote, list = r.data?.apps || [];
          const q = (r.q || '').trim().toLowerCase();
          if (r.id !== '*' || !q) return list;
          return list.filter(a => [a.title, a.name, a.image, a._serverName].some(x => String(x || '').toLowerCase().includes(q)));
        },

        // Danh sách gộp: thay phần app của máy này bằng dữ liệu mới (sau khi cập nhật / thao tác trên máy này)
        _mergeLocal() {
          const d = this.remote.data;
          this.apps.forEach(a => { a._server = ''; a._serverName = this.t('svThis'); });
          d.apps = [...this.apps, ...d.apps.filter(a => a._server)]
            .sort((a, b) => (!!b.has_update - !!a.has_update) || String(a.title).localeCompare(String(b.title)) || a._serverName.localeCompare(b._serverName));
          d.summary = { total: d.apps.length, updates: d.apps.filter(a => a.has_update).length };
        },

        rkey(app) { return `${app._server ?? this.remote.id}/${app.name}`; },

        async loadRemoteApps() {
          const r = this.remote, id = r.id;
          if (!id) return;
          r.loading = true; r.error = '';
          try {
            const res = await fetch(`/api/servers/${id}/apps`);
            const data = await res.json();
            if (r.id !== id) return;
            if (!res.ok) throw new Error(data.detail || 'Failed');
            data.apps.sort((a, b) => (b.has_update - a.has_update) || a.title.localeCompare(b.title));
            r.data = data;
            const sv = this.srv.list.find(x => x.id === id);  // số app / bản mới trên thanh chọn máy theo dữ liệu mới nhất
            if (sv) sv.status = { ...(sv.status || {}), ok: true, checked: Math.floor(Date.now() / 1000), apps: data.summary || {} };
          } catch (err) { if (r.id === id) { r.error = err.message; r.data = null; } }
          finally { if (r.id === id) r.loading = false; }
        },

        async remoteCheck() {
          const r = this.remote, id = r.id;
          r.checking = true; r.error = '';
          try {
            const { res, data } = await this._postJson(`/api/servers/${id}/check`, {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            await this.loadRemoteApps(); this.refreshServerStatus();
          } catch (err) { r.error = err.message; }
          finally { r.checking = false; }
        },

        confirmRemoteUpdate(app) {
          const s = this.currentServerOf(app);
          this.askConfirm({
            tone: 'update', title: this.t('svUpdateTitle').replace('{app}', app.title),
            message: this.t('svUpdateMsg').replace('{server}', s?.name || '').replace('{from}', app.version || '?').replace('{to}', app.remote_version || '?'),
            confirmLabel: this.t('updateNow'), onConfirm: () => this.startRemoteJob(app, `/api/servers/${s.id}/apps/${encodeURIComponent(app.name)}/update`, s)
          });
        },

        confirmRemoteUpdateAll() {
          const s = this.currentServer(), n = this.remote.data?.summary?.updates || 0;
          this.askConfirm({
            tone: 'update', title: this.t('svUpdateAllTitle').replace('{server}', s?.name || ''),
            message: this.t('svUpdateAllMsg').replace('{n}', n), confirmLabel: this.t('svUpdateAll'),
            onConfirm: () => this.startRemoteJob({ title: this.t('svAllApps') }, `/api/servers/${s.id}/update-all`)
          });
        },

        async startRemoteJob(app, url, server = null) {
          const s = server || this.currentServer(), j = this.remoteJob;
          Object.assign(j, { open: true, server: s, app: app.title, id: '', status: 'starting', log: '', result: {}, error: '' });
          try {
            const { res, data } = await this._postJson(url, {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            j.id = data.id; j.status = data.status;
            this._pollRemoteJob();
          } catch (err) { j.status = 'failed'; j.error = err.message; }
        },

        async _pollRemoteJob() {
          const j = this.remoteJob;
          if (!j.open || !j.id) return;
          try {
            const res = await fetch(`/api/servers/${j.server.id}/jobs/${j.id}`);
            const data = await res.json();
            if (res.ok) {
              j.log = data.log || ''; j.status = data.status; j.result = data.result || {};
              this.$nextTick(() => { const el = document.getElementById('remote-job-log'); if (el) el.scrollTop = el.scrollHeight; });
              if (data.status !== 'running') { this.reloadRemote(); this.refreshServerStatus(); return; }
            } else j.error = data.detail || 'Failed';
          } catch (err) { j.error = err.message; }
          setTimeout(() => this._pollRemoteJob(), 2000);
        },

        async remoteAction(app, action) {
          const s = this.currentServerOf(app), r = this.remote;
          const go = async () => {
            r.busy = this.rkey(app);
            try {
              const { res, data } = await this._postJson(`/api/servers/${s.id}/apps/${encodeURIComponent(app.name)}/${action}`, {});
              if (!res.ok) throw new Error(data.detail || 'Failed');
              this.showToast(this.t('svActionDone').replace('{app}', app.title));
              await this.reloadRemote();
            } catch (err) { this.showToast(err.message); }
            finally { r.busy = ''; }
          };
          if (action === 'stop') {
            this.askConfirm({ tone: 'danger', title: this.t('svStopTitle').replace('{app}', app.title),
                              message: this.t('svStopMsg').replace('{server}', s.name), confirmLabel: this.t('stop'), onConfirm: go });
          } else go();
        },

        // ---------------- API token (0.17) ----------------
        async loadTokens() {
          const st = this.tokenState;
          st.loading = true;
          try {
            const res = await fetch('/api/tokens');
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.items = data.tokens || []; st.loaded = true;
          } catch (err) { this.showToast(err.message); }
          finally { st.loading = false; }
        },

        tokenScopes() {
          return [
            { id: 'read', title: this.t('tkRead'), desc: this.t('tkReadDesc'), cls: 'bg-sky-500/15 text-sky-300' },
            { id: 'update', title: this.t('tkUpdate'), desc: this.t('tkUpdateDesc'), cls: 'bg-amber-500/15 text-amber-300' },
            { id: 'full', title: this.t('tkFull'), desc: this.t('tkFullDesc'), cls: 'bg-rose-500/15 text-rose-300' },
          ];
        },

        tokenScope(id) { return this.tokenScopes().find(s => s.id === id) || this.tokenScopes()[0]; },

        tokenExpiry(t) {
          if (!t.expires) return this.t('tkNoExpiry');
          return (t.expired ? this.t('tkExpired') : this.t('tkExpires')) + ' ' + this.formatTs(t.expires);
        },

        openTokenForm() {
          Object.assign(this.tokenState, { created: '', error: '' });
          this.tokenState.form = { open: true, name: '', scope: 'read', days: 90, ips: '' };
        },

        async createToken() {
          const st = this.tokenState, f = st.form;
          st.busy = true; st.error = '';
          try {
            const { res, data } = await this._postJson('/api/tokens', { name: f.name, scope: f.scope, days: Number(f.days) || 0, ips: f.ips });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.created = data.token;
            this.loadTokens();
          } catch (err) { st.error = err.message; }
          finally { st.busy = false; }
        },

        closeTokenForm() {
          this.tokenState.form.open = false;
          this.tokenState.created = '';  // token không còn trong bộ nhớ trang
        },

        confirmDeleteToken(t) {
          this.askConfirm({
            tone: 'danger', title: this.t('tkDeleteTitle'),
            message: `${t.name} (${t.hint}) — ${this.t('tkDeleteMsg')}`,
            confirmLabel: this.t('tkDelete'),
            onConfirm: async () => {
              try {
                const { res, data } = await this._postJson('/api/tokens/delete', { id: t.id });
                if (!res.ok) throw new Error(data.detail || 'Failed');
                this.showToast(this.t('tkDeleted')); this.loadTokens();
              } catch (err) { this.showToast(err.message); }
            }
          });
        },

        tokenExamples() {
          const base = location.origin;
          return [
            { title: 'curl', code: `curl -H "Authorization: Bearer amp_…" ${base}/api/health\n\n# ${this.t('tkExUpdate')}\ncurl -X POST -H "Authorization: Bearer amp_…" ${base}/api/apps/<app>/update\ncurl -H "Authorization: Bearer amp_…" ${base}/api/jobs/<job_id>` },
            { title: 'Home Assistant', code: `# configuration.yaml\nrest:\n  - resource: ${base}/api/health\n    headers:\n      Authorization: "Bearer amp_…"\n    scan_interval: 300\n    sensor:\n      - name: "AppManager updates"\n        value_template: "{{ value_json.apps.updates }}"\n\nrest_command:\n  appmanager_update_all:\n    url: ${base}/api/update-all\n    method: POST\n    headers:\n      Authorization: "Bearer amp_…"` },
            { title: 'Uptime Kuma', code: `${this.t('tkExKuma')}\nURL: ${base}/api/health\nKeyword: "ok"` },
          ];
        },

        settingsSectionTitle() {
          return {
            home: this.t('settingsTitle'), language: this.t('language'), appearance: this.t('appearance'), cache: this.t('setCache'), vuln: this.t('setVuln'), schedule: this.t('setGeneral'), storage: this.t('setStorage'), users: this.t('setUsers'), sso: this.t('setSso'), homeos: this.t('setHomeos'), config: this.t('setConfig'),
            notify: this.t('setNotify'), servers: this.t('setServers'), security: this.t('tabSecurity'), tokens: this.t('setTokens'), history: this.t('tabHistory'), about: this.t('tabAbout'),
          }[this.settingsModal.tab] || this.t('settingsTitle');
        },

        // Trang đầu Cài đặt: nhóm mục (thêm mục mới cho 0.17+ ở đây: API token, máy chủ…)
        settingsMenu() {
          const st = this.dataSetup.status;
          const I = {
            gear: 'M9.594 3.94c.09-.542.56-.94 1.11-.94h2.593c.55 0 1.02.398 1.11.94l.213 1.281c.063.374.313.686.645.87.074.04.147.083.22.127.325.196.72.257 1.075.124l1.217-.456a1.125 1.125 0 011.37.49l1.296 2.247a1.125 1.125 0 01-.26 1.431l-1.003.827c-.293.241-.438.613-.43.992a7.723 7.723 0 010 .255c-.008.378.137.75.43.991l1.004.827c.424.35.534.955.26 1.43l-1.298 2.247a1.125 1.125 0 01-1.369.491l-1.217-.456c-.355-.133-.75-.072-1.076.124a6.47 6.47 0 01-.22.128c-.331.183-.581.495-.644.869l-.213 1.281c-.09.543-.56.94-1.11.94h-2.594c-.55 0-1.019-.398-1.11-.94l-.213-1.281c-.062-.374-.312-.686-.644-.87a6.52 6.52 0 01-.22-.127c-.325-.196-.72-.257-1.076-.124l-1.217.456a1.125 1.125 0 01-1.369-.49l-1.297-2.247a1.125 1.125 0 01.26-1.431l1.004-.827c.292-.24.437-.613.43-.991a6.932 6.932 0 010-.255c.007-.38-.138-.751-.43-.992l-1.004-.827a1.125 1.125 0 01-.26-1.43l1.297-2.247a1.125 1.125 0 011.37-.491l1.216.456c.356.133.751.072 1.076-.124.072-.044.146-.086.22-.128.332-.183.582-.495.644-.869l.214-1.28zM15 12a3 3 0 11-6 0 3 3 0 016 0z',
            disk: 'M20.25 6.375c0 2.278-3.694 4.125-8.25 4.125S3.75 8.653 3.75 6.375m16.5 0c0-2.278-3.694-4.125-8.25-4.125S3.75 4.097 3.75 6.375m16.5 0v11.25c0 2.278-3.694 4.125-8.25 4.125s-8.25-1.847-8.25-4.125V6.375m16.5 5.625c0 2.278-3.694 4.125-8.25 4.125s-8.25-1.847-8.25-4.125',
            bell: 'M14.857 17.082a23.848 23.848 0 005.454-1.31A8.967 8.967 0 0118 9.75V9A6 6 0 006 9v.75a8.967 8.967 0 01-2.312 6.022c1.733.64 3.56 1.085 5.455 1.31m5.714 0a24.255 24.255 0 01-5.714 0m5.714 0a3 3 0 11-5.714 0',
            lock: 'M16.5 10.5V6.75a4.5 4.5 0 10-9 0v3.75m-.75 11.25h10.5a2.25 2.25 0 002.25-2.25v-6.75a2.25 2.25 0 00-2.25-2.25H6.75a2.25 2.25 0 00-2.25 2.25v6.75a2.25 2.25 0 002.25 2.25z',
            clock: 'M12 6v6h4.5m4.5 0a9 9 0 11-18 0 9 9 0 0118 0z',
            servers: 'M5.25 14.25h13.5m-13.5 0a3 3 0 01-3-3m3 3a3 3 0 100 6h13.5a3 3 0 100-6m-16.5-3a3 3 0 013-3h13.5a3 3 0 013 3m-19.5 0a4.5 4.5 0 01.9-2.7L5.737 5.1a3.375 3.375 0 012.7-1.35h7.126c1.062 0 2.062.5 2.7 1.35l2.587 3.45a4.5 4.5 0 01.9 2.7m0 0a3 3 0 01-3 3m0 3h.008v.008h-.008v-.008zm0-6h.008v.008h-.008v-.008zm-3 6h.008v.008h-.008v-.008zm0-6h.008v.008h-.008v-.008z',
            key: 'M15.75 5.25a3 3 0 013 3m3 0a6 6 0 01-7.029 5.912c-.563-.097-1.159.026-1.563.43L10.5 17.25H8.25v2.25H6v2.25H2.25v-2.818c0-.597.237-1.17.659-1.591l6.499-6.499c.404-.404.527-1 .43-1.563A6 6 0 1121.75 8.25z',
            info: 'M11.25 11.25l.041-.02a.75.75 0 011.063.852l-.708 2.836a.75.75 0 001.063.853l.041-.021M21 12a9 9 0 11-18 0 9 9 0 0118 0zm-9-3.75h.008v.008H12V8.25z',
          };
          // tên class viết đầy đủ để Tailwind biên dịch được
          const C = { sky: 'bg-sky-500/15 border-sky-400/35 text-sky-400', emerald: 'bg-emerald-500/15 border-emerald-400/35 text-emerald-400',
            amber: 'bg-amber-500/15 border-amber-400/35 text-amber-400', rose: 'bg-rose-500/15 border-rose-400/35 text-rose-400',
            violet: 'bg-violet-500/15 border-violet-400/35 text-violet-400', slate: 'bg-slate-500/15 border-slate-400/35 text-slate-300 ic-slate' };
          const c = (x) => C[x];
          I.archive = 'M20.25 7.5l-.625 10.632a2.25 2.25 0 01-2.247 2.118H6.622a2.25 2.25 0 01-2.247-2.118L3.75 7.5m8.25 3v6.75m0 0l-3-3m3 3l3-3M3.375 7.5h17.25c.621 0 1.125-.504 1.125-1.125v-1.5c0-.621-.504-1.125-1.125-1.125H3.375c-.621 0-1.125.504-1.125 1.125v1.5c0 .621.504 1.125 1.125 1.125z';
          I.sso = 'M7.864 4.243A7.5 7.5 0 0119.5 10.5c0 2.92-.556 5.709-1.568 8.268M5.742 6.364A7.465 7.465 0 004.5 10.5a7.464 7.464 0 01-1.15 3.993m1.989 3.559A11.209 11.209 0 008.25 10.5a3.75 3.75 0 117.5 0c0 .527-.021 1.049-.064 1.565M12 10.5a14.94 14.94 0 01-3.6 9.75m6.633-4.596a18.666 18.666 0 01-2.485 5.33';
          I.users = 'M15 19.128a9.38 9.38 0 002.625.372 9.337 9.337 0 004.121-.952 4.125 4.125 0 00-7.533-2.493M15 19.128v-.003c0-1.113-.285-2.16-.786-3.07M15 19.128v.106A12.318 12.318 0 018.624 21c-2.331 0-4.512-.645-6.374-1.766l-.001-.109a6.375 6.375 0 0111.964-3.07M12 6.375a3.375 3.375 0 11-6.75 0 3.375 3.375 0 016.75 0zm8.25 2.25a2.625 2.625 0 11-5.25 0 2.625 2.625 0 015.25 0z';
          const admin = this.isAdmin();
          // Không phải Quản trị: chỉ còn tài khoản của mình (mật khẩu / 2FA), lịch sử cập nhật, giới thiệu
          const keep = admin ? null : new Set(['appearance', 'language', 'security', 'history', 'about', 'cache']);
          I.swatch = 'M4.098 19.902a3.75 3.75 0 005.304 0l6.401-6.402M6.75 21A3.75 3.75 0 013 17.25V4.125C3 3.504 3.504 3 4.125 3h5.25c.621 0 1.125.504 1.125 1.125v4.072M6.75 21a3.75 3.75 0 003.75-3.75V8.197M6.75 21h13.125c.621 0 1.125-.504 1.125-1.125v-5.25c0-.621-.504-1.125-1.125-1.125h-4.072M10.5 8.197l2.88-2.88c.438-.439 1.15-.439 1.59 0l3.712 3.713c.44.44.44 1.152 0 1.59l-2.879 2.88M6.75 17.25h.008v.008H6.75v-.008z';
          I.globe = 'M12 21a9.004 9.004 0 008.716-6.747M12 21a9.004 9.004 0 01-8.716-6.747M12 21c2.485 0 4.5-4.03 4.5-9S14.485 3 12 3m0 18c-2.485 0-4.5-4.03-4.5-9S9.515 3 12 3m0 0a8.997 8.997 0 017.843 4.582M12 3a8.997 8.997 0 00-7.843 4.582m15.686 0A11.953 11.953 0 0112 10.5c-2.998 0-5.74-1.1-7.843-2.918m15.686 0A8.959 8.959 0 0121 12c0 .778-.099 1.533-.284 2.253m0 0A17.919 17.919 0 0112 16.5c-3.162 0-6.133-.815-8.716-2.247m0 0A9.015 9.015 0 013 12c0-1.605.42-3.113 1.157-4.418';
          const f = this.settingsForm || {};
          const general = f.auto_update_enabled
            ? this.t('sumAuto').replace('{t}', f.auto_update_time || '03:30').replace('{h}', f.check_interval_hours || 6)
            : this.t('sumCheck').replace('{h}', f.check_interval_hours || 6);
          const chans = (this.notifyState.channels || []).filter(x => x.enabled).length;
          const toks = (this.tokenState.items || []).length;
          const menu = [
            { id: 'pref', label: this.t('grpPersonal'), items: [
              { tab: 'appearance', title: this.t('appearance'), desc: this.uiSummary(), icon: I.swatch, color: c('violet') },
              { tab: 'language', title: this.t('language'), desc: this.langName(this.lang), icon: I.globe, color: c('sky') },
            ] },
            { id: 'main', label: this.t('grpGeneral'), items: [
              { tab: 'schedule', title: this.t('setGeneral'), desc: this.settingsBase ? general : this.t('setGeneralDesc'), icon: I.gear, color: c('sky') },
              { tab: 'storage', title: this.t('setStorage'), desc: st?.missing_count ? this.t('dataFoldersMissing').replace('{n}', st.missing_count) : this.t('setStorageDesc'), warn: !!st?.missing_count, icon: I.disk, color: c('emerald') },
              { tab: 'notify', title: this.t('setNotify'), desc: chans ? this.t('sumChannels').replace('{n}', chans) : this.t('setNotifyDesc'), icon: I.bell, color: c('amber') },
              { tab: 'servers', title: this.t('setServers'), desc: this.srv.list.length ? this.t('svCount').replace('{n}', this.srv.list.length) : this.t('setServersDesc'), icon: I.servers, color: c('violet') },
            ] },
            { id: 'safety', label: this.t('grpSecurity'), items: [
              { tab: 'vuln', title: this.t('setVuln'), desc: this.vuln.data?.settings?.enabled ? this.t('vulnOnDesc').replace('{s}', this.t('vulnSched_' + this.vuln.data.settings.schedule)) : this.t('vulnOffDesc'),
                icon: 'M9 12.75L11.25 15 15 9.75m-3-7.036A11.959 11.959 0 013.598 6 11.99 11.99 0 003 9.749c0 5.592 3.824 10.29 9 11.623 5.176-1.332 9-6.03 9-11.622 0-1.31-.21-2.571-.598-3.751h-.152c-3.196 0-6.1-1.248-8.25-3.285z', color: c('emerald') },
              { tab: 'security', title: this.t('tabSecurity'), desc: this.security.totp_enabled ? this.t('sum2faOn') : this.t('sum2faOff'), icon: I.lock, color: c('rose') },
              { tab: 'sso', title: this.t('setSso'), desc: this.ssoState.cfg?.enabled ? this.t('ssoOnWith').replace('{p}', this.ssoState.cfg.label || 'SSO') : this.t('setSsoDesc'), icon: I.sso, color: c('violet') },
              { tab: 'homeos', title: this.t('setHomeos'), desc: this.homeosLink.cfg?.enabled ? this.t('hlOnWith').replace('{u}', this.homeosLink.cfg.account) : this.t('setHomeosDesc'),
                icon: 'M2.25 12l8.954-8.955c.44-.439 1.152-.439 1.591 0L21.75 12M4.5 9.75v10.125c0 .621.504 1.125 1.125 1.125H9.75v-4.875c0-.621.504-1.125 1.125-1.125h2.25c.621 0 1.125.504 1.125 1.125V21h4.125c.621 0 1.125-.504 1.125-1.125V9.75M8.25 21h8.25', color: c('sky') },
              { tab: 'users', title: this.t('setUsers'), desc: this.usersState.list.length > 1 ? this.t('usCount').replace('{n}', this.usersState.list.length) : this.t('setUsersDesc'), icon: I.users, color: c('emerald') },
              { tab: 'config', title: this.t('setConfig'), desc: this.t(this.cfgOverdue() ? 'cfgRemindShort' : 'setConfigDesc'), icon: I.archive, color: c('amber') },
              { tab: 'tokens', title: this.t('setTokens'), desc: toks ? this.t('sumTokens').replace('{n}', toks) : this.t('setTokensDesc'), icon: I.key, color: c('sky') },
            ] },
            { id: 'about', label: this.t('grpOther'), items: [
              { tab: 'history', title: this.t('tabHistory'), desc: (this.updateHistory || []).length ? this.t('sumHistory').replace('{n}', this.updateHistory.length) : this.t('setHistoryDesc'), icon: I.clock, color: c('violet') },
              { tab: 'about', title: this.t('tabAbout'), desc: this.t('setAboutDesc'), icon: I.info, color: c('slate') },
              { tab: 'cache', title: this.t('setCache'), desc: this.t('setCacheDesc'),
                icon: 'M16.023 9.348h4.992v-.001M2.985 19.644v-4.992m0 0h4.992m-4.993 0l3.181 3.183a8.25 8.25 0 0013.803-3.7M4.031 9.865a8.25 8.25 0 0113.803-3.7l3.181 3.182m0-4.991v4.99', color: c('sky') },
            ] },
          ];
          if (!keep) return menu;
          return menu.map(g => ({ ...g, items: g.items.filter(it => keep.has(it.tab)) })).filter(g => g.items.length);
        },

  };
});
