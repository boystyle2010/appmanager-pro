/* AppManager Pro — phần app-deploy.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // ---------------- + Deploy New App ----------------
        openDeployModal() {
          this.deployModal = {
            open: true, tab: 'yaml', appName: '', rawYaml: '',
            quick: {
              app_name: '', title: '', image: '', icon: '',
              ports: [{host:'', container:'', protocol:'tcp'}],
              volumes: [], environment: [{key:'TZ', value:'America/Denver'}]
            },
            feedback: '', feedbackOk: true, deploying: false, done: false, logs: '', ws: null
          };
        },

        closeDeployModal() {
          if (this.deployModal.deploying) return;
          if (this.deployModal.ws) this.deployModal.ws.close();
          this.deployModal.open = false;
        },

        loadSampleCompose() {
          this.deployModal.appName = 'homepage-demo';
          this.deployModal.rawYaml = `name: homepage-demo\n\nservices:\n  homepage-demo:\n    image: nginx:alpine\n    container_name: homepage-demo\n    restart: unless-stopped\n    ports:\n      - target: 80\n        published: "8880"\n        protocol: tcp\n\nx-casaos:\n  architectures:\n    - amd64\n    - arm64\n  main: homepage-demo\n  category: Utilities\n  index: /\n  port_map: "8880"\n  scheme: http\n  title:\n    en_US: Nginx Demo\n`;
        },

        async switchDeployTab(nextTab) {
          if (nextTab === this.deployModal.tab) return;
          this.deployModal.feedback = '';
          if (this.deployModal.tab === 'quick' && nextTab === 'yaml' && this.deployModal.quick.image.trim()) {
            const ok = await this._generateDeployYamlFromQuick();
            if (!ok) return;
          }
          this.deployModal.tab = nextTab;
        },

        async _generateDeployYamlFromQuick() {
          const res = await fetch('/api/deploy/generate', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ ...this.deployModal.quick, app_id: this.deployModal.quick.app_name })
          });
          const data = await res.json();
          if (!res.ok) {
            this.deployModal.feedbackOk = false;
            this.deployModal.feedback = data.detail || 'Invalid form values';
            return false;
          }
          this.deployModal.appName = data.app_id || this.deployModal.quick.app_name;
          this.deployModal.rawYaml = data.raw_yaml;
          return true;
        },

        async validateDeploy() {
          this.deployModal.feedback = '';
          if (this.deployModal.tab === 'quick') {
            if (!(await this._generateDeployYamlFromQuick())) return;
          }
          const res = await fetch('/api/deploy/validate', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ raw_yaml: this.deployModal.rawYaml })
          });
          const data = await res.json();
          this.deployModal.feedbackOk = !!data.ok;
          this.deployModal.feedback = data.message || data.detail || '';
          this._lintFromCheck('deployModal', data);
        },

        async startDeploy() {
          this.deployModal.feedback = '';
          if (this.deployModal.tab === 'quick') {
            if (!(await this._generateDeployYamlFromQuick())) return;
          }
          if (!this.deployModal.rawYaml.trim()) {
            this.deployModal.feedbackOk = false;
            this.deployModal.feedback = 'YAML content cannot be empty.';
            return;
          }

          this.deployModal.deploying = true;
          this.deployModal.done = false;
          this.deployModal.logs = '';

          const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
          const ws = new WebSocket(`${proto}//${window.location.host}/ws/deploy`);
          this.deployModal.ws = ws;

          let deployOk = false;
          ws.onopen = () => {
            ws.send(JSON.stringify({
              app_id: this.deployModal.appName,
              raw_yaml: this.deployModal.rawYaml
            }));
          };

          ws.onmessage = (event) => {
            let text = String(event.data);
            if (text.includes('__DEPLOY_OK__')) {
              deployOk = true;
              text = text.replace('__DEPLOY_OK__\n', '').replace('__DEPLOY_OK__', '');
            }
            this.deployModal.logs += text;
            this.$nextTick(() => { const b = this.$refs.deployLogBox; if (b) b.scrollTop = b.scrollHeight; });
          };

          ws.onclose = (event) => {
            this.deployModal.deploying = false;
            this.deployModal.done = true;
            this.deployModal.ws = null;
            if (event.code === 4401) { window.location.href = '/login'; return; }
            if (deployOk) {
              const name = this.deployModal.appName || '';
              this.showToast(this.tf('deployedToast', { name }));
              this.loadApps();
            }
          };
        },

        // ---------------- Storage & Prune SSD ----------------
        async loadStorage() {
          this.storageState.loading = true;
          try {
            const res = await fetch('/api/system/storage');
            if (res.ok) this.storageState.data = await res.json();
          } finally {
            this.storageState.loading = false;
          }
        },

        async runPrune() {
          this.storageState.pruning = true;
          this.storageState.lastFreed = '';
          try {
            const res = await fetch('/api/system/prune', {
              method: 'POST', headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify(this.pruneOpts)
            });
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Prune failed');
            this.storageState.data = data.storage;
            const msg = this.tf('freedToast', { size: data.freed_display });
            this.storageState.lastFreed = msg;
            this.showToast(msg);
            if (this.pruneOpts.prune_containers) await this.loadApps();
          } catch (err) {
            this.showToast(err.message);
          } finally {
            this.storageState.pruning = false;
          }
        },

        async init() {
          if (!dict[this.lang]) await this.ensureLang(this.lang);
          if (!dict[this.lang]) this.lang = 'en';
          document.documentElement.lang = this.lang;
          this.$watch(() => [this.confirmModal, this.actionSheet, this.logModal, this.batchModal, this.deployModal, this.updateModal,
                             this.editModal, this.uninstallModal, this.taskModal, this.settingsModal, this.restorePicker, this.restoreRun, this.updateAllPicker, this.versionPicker, this.dupPopup, this.dataSetup, this.dataFolders, this.tokenState.form, this.apiDocs, this.srv.form, this.remoteJob, this.composeHint, this.runCmd, this.usersState.form, this.vuln.modal].some(m => m && m.open), (open) => {
            const b = document.body, h = document.documentElement;
            if (open) {
              this._lockY = window.scrollY || 0;
              b.style.top = `-${this._lockY}px`;
              b.classList.add('modal-open'); h.classList.add('modal-open');
            } else {
              b.classList.remove('modal-open'); h.classList.remove('modal-open');
              b.style.top = '';
              window.scrollTo(0, this._lockY || 0);
            }
          });
          // Bấm thông báo "có bản cập nhật" -> mở thẳng danh sách cần cập nhật
          // ?app=<tên container> (Home OS mở thẳng 1 app) -> mở cửa sổ chi tiết / cập nhật của app đó
          let deepApp = '';
          try {
            const q = new URLSearchParams(location.search);
            const dl = JSON.parse(sessionStorage.getItem('amp_deeplink') || 'null');  // _embed.html (giữ qua trang đăng nhập)
            sessionStorage.removeItem('amp_deeplink');
            deepApp = (dl && dl.app) || '';
            if (q.get('filter') === 'updates' || (dl && dl.filter === 'updates')) this.filter = 'updates';
            if (q.has('filter') || q.has('r') || q.has('app') || q.has('embed')) history.replaceState(null, '', location.pathname);
          } catch (e) {}
          if (this.embedded) {
            this._embedPost('homeos:ready');
            window.addEventListener('message', (e) => {
              const d = e.data;
              if (e.source !== window.parent || !d || typeof d !== 'object') return;
              if (d.type === 'homeos:update-info') this.hosUpd = { ...(this.hosUpd || {}), available: !!d.available, hasUpdate: !!d.hasUpdate };
              else if (d.type === 'homeos:update-progress') this.hosUpd = { available: true, ...(this.hosUpd || {}), ...d };
            });
            this._embedPost('homeos:update-info');
          }
          await this.loadMe();
          await this.loadApps();
          if (window.AMP_BOOT_DONE) window.AMP_BOOT_DONE();  // _splash.html: đóng màn hình mở app
          if (deepApp) {
            const a = this.apps.find(x => x.name === deepApp);
            if (a) this.openUpdateModal(a);
          }
          if (this.isAdmin()) this.checkDataSetup();
          this.loadServers(true);
          const stale = !this.lastChecked || (Date.now() - new Date(this.lastChecked).getTime()) > 3600000;
          if (stale && !this.checkingUpdates && this.canUpdate()) this.checkUpdates(true);
        },

        // ---------------- Tài khoản & quyền (0.22) ----------------
        async loadMe() {
          try {
            const res = await fetch('/api/auth/me');
            if (res.status === 401) { window.location.href = '/login'; return; }
            if (res.ok) this.me = await res.json();
          } catch (_) {}
        },
        isAdmin() { return this.me.role === 'admin'; },
        canUpdate() { return this.me.role === 'admin' || this.me.role === 'operator'; },
        roleLabel(r) { return this.t('role_' + (r || 'admin')); },

        async loadUsers() {
          const st = this.usersState;
          st.loading = true;
          try {
            const res = await fetch('/api/users');
            if (res.ok) st.list = (await res.json()).users || [];
          } catch (_) {}
          finally { st.loading = false; }
        },

        openUserForm(u = null) {
          this.usersState.form = u
            ? { open: true, isNew: false, username: u.username, role: u.role, password: '', disabled: u.disabled, busy: false, error: '', self: u.username === this.me.username, user: u }
            : { open: true, isNew: true, username: '', role: 'viewer', password: '', disabled: false, busy: false, error: '', self: false, user: null };
        },

        async saveUserForm() {
          const f = this.usersState.form;
          f.busy = true; f.error = '';
          try {
            const body = { new: f.isNew, username: f.username.trim(), role: f.role, password: f.password || null };
            if (!f.isNew) body.disabled = f.disabled;
            const { res, data } = await this._postJson('/api/users', body);
            if (!res.ok) throw new Error(data.detail || 'Failed');
            f.open = false;
            this.showToast(f.isNew ? this.t('usAdded').replace('{u}', body.username) : this.t('usSaved').replace('{u}', body.username));
            if (data.self_changed) { await this.loadMe(); if (!this.isAdmin()) { this.settingsModal.tab = 'home'; } }
            await this.loadUsers();
          } catch (err) { f.error = err.message; }
          finally { f.busy = false; }
        },

        confirmDeleteUser() {
          const f = this.usersState.form;
          this.askConfirm({
            tone: 'danger', title: this.t('usDeleteTitle').replace('{u}', f.username), message: this.t('usDeleteMsg'),
            confirmLabel: this.t('delete'),
            onConfirm: async () => {
              const { res, data } = await this._postJson('/api/users/delete', { username: f.username });
              if (!res.ok) { this.showToast(data.detail || 'Failed'); return; }
              f.open = false;
              this.showToast(this.t('usDeleted').replace('{u}', f.username));
              this.loadUsers();
            }
          });
        },

        // ---------------- Sao lưu / khôi phục cấu hình AppManager (0.24) ----------------
        async loadConfigBackup() {
          const st = this.cfgState;
          st.loading = true;
          try {
            const res = await fetch('/api/config/sections');
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.sections = data.sections; st.current = data.current; st.safety = data.safety || [];
            st.sealed = !!data.sealed; st.lastExport = data.last_export || 0;
            if (!Object.keys(st.exp.sel).length) data.sections.forEach(x => { st.exp.sel[x] = true; });
          } catch (err) { this.showToast(err.message); }
          finally { st.loading = false; }
        },

        // Bí mật đã khoá bằng file khoá mà hơn 30 ngày chưa xuất bản đủ mọi phần
        cfgOverdue() { const s = this.cfgState; return s.sealed && Date.now() / 1000 - s.lastExport > 30 * 86400; },

        cfgCount(sum, sec) {
          const x = (sum || {})[sec];
          if (!x) return '';
          if (sec === 'sso') return x.issuer ? (x.enabled ? this.t('cfgSsoOn').replace('{p}', x.label || 'SSO') : this.t('cfgSsoOff')) : this.t('cfgNone');
          return x.count ? this.t('cfgItems').replace('{n}', x.count) : this.t('cfgNone');
        },

        _download(name, text) {
          const blob = new Blob([text], { type: 'application/octet-stream' });
          const a = document.createElement('a');
          a.href = URL.createObjectURL(blob); a.download = name; document.body.appendChild(a); a.click();
          setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 1500);
        },

        async exportConfig() {
          const e = this.cfgState.exp;
          e.error = '';
          if (e.pw.length < 8) { e.error = this.t('cfgPwShort'); return; }
          if (e.pw !== e.pw2) { e.error = this.t('pwMismatch'); return; }
          e.busy = true;
          try {
            const sections = this.cfgState.sections.filter(x => e.sel[x]);
            const { res, data } = await this._postJson('/api/config/export', { password: e.pw, sections });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this._download(data.filename, data.data);
            this.showToast(this.t('cfgExported').replace('{f}', data.filename));
            e.pw = ''; e.pw2 = '';
            if (sections.length === this.cfgState.sections.length) this.cfgState.lastExport = Math.floor(Date.now() / 1000);
          } catch (err) { e.error = err.message; }
          finally { e.busy = false; }
        },

        pickConfigFile(ev, i = this.cfgState.imp) {
          const f = ev.target.files && ev.target.files[0];
          Object.assign(i, { name: '', text: '', info: null, sel: {}, error: '', result: null });
          if (!f) return;
          if (f.size > 20 * 1024 * 1024) { i.error = this.t('cfgTooBig'); return; }
          const r = new FileReader();
          r.onload = () => { i.name = f.name; i.text = String(r.result || ''); };
          r.onerror = () => { i.error = this.t('cfgReadFail'); };
          r.readAsText(f);
        },

        // Chỉ mở ra xem: không có nút khôi phục, mật khẩu và nội dung file bỏ ngay sau khi xem được
        async verifyConfig() {
          const v = this.cfgState.ver;
          v.busy = true; v.error = ''; v.info = null;
          try {
            const { res, data } = await this._postJson('/api/config/inspect', { data: v.text, password: v.pw });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            v.info = data; v.pw = ''; v.text = '';
          } catch (err) { v.error = err.message; }
          finally { v.busy = false; }
        },

        cfgVerifyRows() {
          const { header: h, summary: s, secrets } = this.cfgState.ver.info;
          const n = (x) => x ? x.count : 0;
          return [
            [this.t('cfgVerifyDate'), (h.created || '?').replace('T', ' ').slice(0, 16)],
            [this.t('cfgVerifyVersion'), h.app_version || '?'],
            [this.t('cfgSec_accounts'), n(s.accounts)],
            [this.t('cfgVerifyAdmin'), this.t(s.accounts?.admins ? 'cfgVerifyYes' : 'cfgVerifyNo')],
            [this.t('cfgSec_settings'), n(s.settings)],
            [this.t('cfgVerifySecrets'), secrets],
          ];
        },

        async inspectConfig() {
          const i = this.cfgState.imp;
          i.busy = true; i.error = ''; i.info = null; i.result = null;
          try {
            const { res, data } = await this._postJson('/api/config/inspect', { data: i.text, password: i.pw });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            i.info = data; i.sel = {};
            (data.header.sections || []).forEach(x => { i.sel[x] = true; });
          } catch (err) { i.error = err.message; }
          finally { i.busy = false; }
        },

        confirmRestoreConfig() {
          const i = this.cfgState.imp;
          const secs = (i.info?.header.sections || []).filter(x => i.sel[x]);
          if (!secs.length) { i.error = this.t('cfgPickOne'); return; }
          const acc = secs.includes('accounts') && i.info.summary.accounts;
          const lost = acc && !acc.items.some(u => u.username.toLowerCase() === this.me.username.toLowerCase());
          this.askConfirm({
            tone: 'danger', title: this.t('cfgRestoreTitle'),
            message: this.t('cfgRestoreMsg').replace('{s}', secs.map(x => this.t('cfgSec_' + x)).join(', ')) + (lost ? ' ' + this.t('cfgRestoreLoseMe') : ''),
            confirmLabel: this.t('cfgRestoreBtn'), onConfirm: () => this.restoreConfig(secs)
          });
        },

        async restoreConfig(secs) {
          const i = this.cfgState.imp;
          i.busy = true; i.error = '';
          try {
            const { res, data } = await this._postJson('/api/config/restore', { data: i.text, password: i.pw, sections: secs });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            i.result = data; i.pw = '';
            this.showToast(this.t('cfgRestored'));
            if (data.signed_out) { setTimeout(() => { window.location.href = '/login'; }, 2500); return; }
            await this.loadMe(); this.loadConfigBackup(); this.loadApps();
          } catch (err) { i.error = err.message; }
          finally { i.busy = false; }
        },

        // ---------------- SSO / OIDC (0.23) ----------------
        async loadSso() {
          const st = this.ssoState;
          st.loading = true; st.error = ''; st.test = null; st.saved = false;
          try {
            const res = await fetch('/api/sso');
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.cfg = data.config; st.form = { ...data.config }; st.secret = ''; st.redirect = data.redirect_uri;
          } catch (err) { st.error = err.message; }
          finally { st.loading = false; }
        },

        _ssoBody() {
          const f = this.ssoState.form;
          const body = {};
          for (const k of ['enabled', 'label', 'issuer', 'client_id', 'scopes', 'username_claim', 'groups_claim', 'admin_groups', 'operator_groups',
                           'viewer_groups', 'default_role', 'auto_create', 'link_existing', 'verify_tls', 'public_url']) body[k] = f[k];
          if (this.ssoState.secret) body.client_secret = this.ssoState.secret;
          return body;
        },

        async testSso() {
          const st = this.ssoState;
          st.testing = true; st.test = null;
          try {
            const { data } = await this._postJson('/api/sso/test', this._ssoBody());
            st.test = data;
          } catch (err) { st.test = { ok: false, error: err.message }; }
          finally { st.testing = false; }
        },

        async saveSso() {
          const st = this.ssoState;
          st.saving = true; st.error = ''; st.saved = false;
          try {
            const { res, data } = await this._postJson('/api/sso', this._ssoBody());
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.cfg = data.config; st.form = { ...data.config }; st.secret = ''; st.redirect = data.redirect_uri; st.saved = true;
            this.showToast(this.t('ssoSaved'));
          } catch (err) { st.error = err.message; }
          finally { st.saving = false; }
        },

        // Đăng nhập từ Home OS (0.29): bật / tài khoản / mã liên kết (chỉ hiện 1 lần khi tạo)
        async loadHomeosLink() {
          const st = this.homeosLink;
          st.loading = true; st.error = '';
          try {
            const res = await fetch('/api/homeos-link');
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.cfg = data.config; st.accounts = data.accounts;
            st.form = { enabled: data.config.enabled, account: data.config.account || (this.me?.username || '') };
          } catch (err) { st.error = err.message; }
          finally { st.loading = false; }
        },

        async saveHomeosLink() {
          const st = this.homeosLink;
          st.saving = true; st.error = '';
          try {
            const { res, data } = await this._postJson('/api/homeos-link', { enabled: st.form.enabled, account: st.form.account });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.cfg = data.config;
            this.showToast(this.t('hlSaved'));
          } catch (err) { st.error = err.message; st.form.enabled = st.cfg?.enabled || false; }
          finally { st.saving = false; }
        },

        async newHomeosSecret() {
          const st = this.homeosLink;
          st.saving = true; st.error = ''; st.confirmNew = false;
          try {
            const { res, data } = await this._postJson('/api/homeos-link/secret', {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            st.secret = data.secret; st.cfg = data.config;
          } catch (err) { st.error = err.message; }
          finally { st.saving = false; }
        },

        // Người có trong nhật ký (để lọc): tài khoản + Token + tên đã xuất hiện
        auditPeople() {
          const names = new Set(this.usersState.list.map(u => u.username));
          this.auditItems.forEach(a => { if (a.username) names.add(a.username); });
          if (this.auditUser) names.add(this.auditUser);
          return [...names].sort((a, b) => a.localeCompare(b));
        },

        handleShortcut(e) {
          if (e.key === '/' && document.activeElement.tagName !== 'INPUT' && document.activeElement.tagName !== 'TEXTAREA' && this.$refs.searchInput) {
            e.preventDefault(); this.$refs.searchInput.focus();
          }
        },

        avatarGradient(title) {
          let h = 0;
          for (let i = 0; i < title.length; i++) h = title.charCodeAt(i) + ((h << 5) - h);
          return gradients[Math.abs(h) % gradients.length];
        },

        shortImage(img) { return (img || '').replace(/^docker\.io\/(library\/)?/, ''); },

        formatRelativeTime(iso) {
          if (!iso) return '';
          const mins = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 60000));
          if (mins < 1) return this.t('justNow');
          if (mins < 60) return `${mins}m`;
          const hrs = Math.floor(mins / 60);
          return `${hrs}h ${mins % 60}m`;
        },

        async setLang(code) {
          if (!(await this.ensureLang(code)) && !dict[code]) { this.showToast('Cannot load language file'); return; }
          this.lang = code;
          try { localStorage.setItem('amp_lang', code); } catch (_) {}
          document.documentElement.lang = code;
        },

        // Xoá bộ nhớ đệm giao diện (PWA / Safari đôi khi giữ bản cũ): xoá Cache Storage, tải lại các file giao diện
        // bỏ qua bộ nhớ đệm HTTP, cập nhật Service Worker (KHÔNG gỡ — Web Push cần nó), rồi tải lại trang.
        // Giữ nguyên: đăng nhập (cookie), cài đặt Giao diện / ngôn ngữ (localStorage), thiết bị nhận Web Push.
        cacheBusy: false,
        cacheState: { stats: null, busy: '' },
        fmtBytes(b) { b = b || 0; return b < 1024 ? b + ' B' : b < 1048576 ? (b / 1024).toFixed(1) + ' KB' : (b / 1048576).toFixed(1) + ' MB'; },
        async loadCaches() {
          try { const r = await fetch('/api/system/caches'); if (r.ok) this.cacheState.stats = await r.json(); } catch (_) {}
        },
        // Bộ đệm trên máy chủ (Quản trị): có hộp xác nhận + nói rõ sẽ mất gì / giữ gì
        clearServerCache(kind) {
          this.askConfirm({ tone: kind === 'resources' ? 'danger' : 'primary', title: this.t('cc_' + kind), message: this.t('ccConfirm_' + kind),
            confirmLabel: this.t('ccClearBtn'), onConfirm: async () => {
              this.cacheState.busy = kind;
              try {
                const { res, data } = await this._postJson('/api/system/caches/clear', { kind });
                if (!res.ok) throw new Error(data.detail || 'Failed');
                this.showToast(this.t('ccDone').replace('{n}', data.cleared ?? 0));
                if (kind === 'updates') this.checkUpdates(true);
                if (kind === 'http' && this.loadApiStatus) this.loadApiStatus();
              } catch (e) { this.showToast(e.message); }
              finally { this.cacheState.busy = ''; this.loadCaches(); }
            } });
        },
        // Đưa Giao diện trên thiết bị này + đèn trang đăng nhập về mặc định (không đụng cài đặt trên máy chủ)
        resetDeviceUi() {
          this.askConfirm({ tone: 'primary', title: this.t('ccUiReset'), message: this.t('ccConfirm_ui'), confirmLabel: this.t('ccResetBtn'), onConfirm: () => {
            ['amp_ui', 'amp_lamp_on', 'amp_lamp_color', 'amp_banner_dismissed'].forEach(k => { try { localStorage.removeItem(k); } catch (_) {} });
            this.ui = { accent: 'sky', text: 'm', radius: 'soft', icons: 'tint', appIcon: 'default', blur: 40, opacity: 10 };
            this.uiBase = { ...this.ui }; this.applyUi();
            this.showToast(this.t('ccUiResetDone'));
          } });
        },
        async clearCache() {
          if (this.cacheBusy) return;
          this.cacheBusy = true;
          try { if (window.caches) for (const k of await caches.keys()) await caches.delete(k); } catch (_) {}
          try {
            const urls = [...document.querySelectorAll('link[rel="stylesheet"][href^="/static/"], script[src^="/static/"]')]
              .map(el => el.getAttribute('href') || el.getAttribute('src'));
            urls.push('/', '/login', '/manifest.json', '/sw.js');
            await Promise.all(urls.map(u => fetch(u, { cache: 'reload', credentials: 'same-origin' }).catch(() => null)));
          } catch (_) {}
          try { const reg = await navigator.serviceWorker?.getRegistration('/'); await reg?.update(); } catch (_) {}
          try { sessionStorage.removeItem('amp_reload_for'); } catch (_) {}
          this.showToast(this.t('clearCacheDone'));
          setTimeout(() => window.location.replace('/?r=' + Date.now()), 700);
        },

  };
});
