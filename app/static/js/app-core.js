/* AppManager Pro — phần app-core.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        lang: window.AMP_pickLang ? window.AMP_pickLang() : (localStorage.getItem('amp_lang') || 'en'),
        i18nRev: 0,
        theme: (window.AMP_EMBED && window.AMP_EMBED.theme) || localStorage.getItem('amp_theme') || 'dark',
        // Đang chạy trong Home OS (app lõi, ?embed=homeos): nút "‹ Home OS", màu / sáng tối theo Home OS
        embedded: !!window.AMP_EMBED,
        // Cập nhật chính AppManager qua Home OS (nhúng trong Home OS): Home OS gọi API cập nhật
        // của AppManager rồi gửi lại tiến trình { available, hasUpdate, phase, percent, label, note, error }.
        hosUpd: null,
        bannerDismissKey: localStorage.getItem('amp_banner_dismissed') || '',
        envMode: 'docker',
        apps: [],
        lastChecked: '',
        checkingUpdates: false,
        summary: { total: 0, running: 0, stopped: 0, casaos: 0, docker: 0, updates: 0 },
        search: '',
        filter: 'all',
        sortMode: (() => { try { return localStorage.getItem('amp_sort') || 'smart'; } catch (_) { return 'smart'; } })(),
        sortMenuOpen: false,
        sortOptions: ['smart', 'name_asc', 'name_desc', 'running', 'stopped'],
        loading: true,
        busyId: null,
        error: '',
        toast: { show: false, message: '' },

        confirmModal: { open: false, tone: 'primary', title: '', message: '', confirmLabel: '', onConfirm: null },
        actionSheet: { open: false, app: null },
        logModal: { open: false, title: '', containerName: '', lines: '', ws: null, mode: 'live', q: '', level: '', server: null, loading: false, info: null, error: '' },
        historyLog: { id: null, text: '', loading: false },
        // Compose editor: problems found while typing (/api/compose/lint) per modal; lintState = checked at least once
        yamlLint: { editModal: [], deployModal: [] },
        lintState: { editModal: false, deployModal: false },
        batchModal: { open: false, running: false, items: [], doneCount: 0, succeeded: 0, failed: 0, logs: '', ws: null, showLog: false, shown: 0, tick: 0, run: 0 },
        deployModal: {
          open: false, tab: 'yaml', appName: '', rawYaml: '',
          quick: { app_name: '', title: '', image: '', icon: '', ports: [{host:'', container:'', protocol:'tcp'}], volumes: [], environment: [{key:'TZ', value:'America/Denver'}] },
          feedback: '', feedbackOk: true, deploying: false, done: false, logs: '', ws: null
        },
        updateModal: {
          open: false, loading: false, updating: false, checking: false, app: null,
          changelogHtml: '', changelogError: '', releaseTag: '', releaseUrl: '',
          autoUpdate: false, policy: null, policySaving: false, customRepo: '', showRepoInput: false, updateLogs: '', ws: null, preview: null,
          bg: false, bgResult: '', shown: 0, showLog: false, closed: false, tick: 0, run: 0, browse: false
        },
        // Tiến trình cập nhật đang chạy (giữ nguyên khi mở changelog app khác)
        liveUpdate: null,
        editModal: {
          open: false, loading: false, saving: false, tab: 'ui',
          app: null, composePath: '', rawYaml: '', ui: null, otherComposeFiles: [], skippedComposeFiles: [], dupBusy: false,
          backups: [], feedback: '', feedbackOk: true, feedbackLogs: '', progress: null,
          sec: { container: true, ports: true, volumes: false, env: false, casaos: false }
        },
        // Theo dõi nền sau "Lưu & Áp dụng" compose: { <tên app>: { remaining, title } } (apply-status phase 'watch')
        composeWatch: {},
        uninstallModal: {
          open: false, running: false, app: null,
          removeCompose: true, removeImages: false, removeAppdata: false,
          confirmName: '', error: ''
        },
        taskModal: { open: false, connected: false, data: null, ws: null },
        taskSort: 'cpu',
        settingsModal: { open: false, tab: 'home' },
        about: {},
        settingsBase: null,
        // Giao diện theo thiết bị (localStorage amp_ui): xem trước ngay, Lưu / Huỷ ở thanh thay đổi
        ui: (() => { const d = { accent: 'sky', text: 'm', radius: 'soft', icons: 'tint', appIcon: 'default', blur: 40, opacity: 10, splash: true, zoom: false };
          try { return { ...d, ...JSON.parse(localStorage.getItem('amp_ui') || '{}') }; } catch (_) { return d; } })(),
        uiBase: null,
        settingsForm: {
          check_interval_hours: 6, auto_update_enabled: false,
          auto_update_time: '03:30', prune_old_images: true, auto_rollback: true, health_wait_seconds: 25,
          auto_prune_enabled: false, auto_prune_freq: 'weekly', auto_prune_weekday: 6, auto_prune_time: '04:00',
          auto_prune_images: 'dangling', auto_prune_cache: true, auto_prune_next_run: '', auto_prune_last: '',
          backup_before_update: true, backup_max_mb: 2048, backup_file_max_mb: 50, backup_keep: 3,
          github_token: '', has_github_token: false
        },
        storageState: { loading: false, pruning: false, data: null, lastFreed: '' },
        pruneOpts: {
          prune_images: true, all_unused_images: false,
          prune_build_cache: true, prune_containers: false, prune_volumes: false
        },
        updateHistory: [],
        security: { loading: false, totp_enabled: false, backup_codes_left: 0, setup: null, code: '',
                    backupCodes: [], disablePw: '', disableCode: '', regenCode: '', busy: false },
        pwForm: { current: '', next: '', confirm: '', busy: false },
        auditItems: [], auditUser: '',
        me: { username: '', role: 'admin', auth_source: 'local' },
        cfgState: { loading: false, sections: [], current: {}, safety: [], exp: { pw: '', pw2: '', sel: {}, busy: false, error: '' },
                    imp: { name: '', text: '', pw: '', info: null, sel: {}, busy: false, error: '', result: null },
                    ver: { name: '', text: '', pw: '', info: null, busy: false, error: '' }, sealed: false, lastExport: 0 },
        diag: { text: '', busy: false },
        homeosLink: { cfg: null, accounts: [], form: { enabled: false, account: '' }, secret: '', confirmNew: false, loading: false, saving: false, error: '' },
        ssoState: { cfg: null, form: {}, secret: '', redirect: '', loading: false, saving: false, testing: false, test: null, error: '', saved: false },
        usersState: { list: [], loading: false, form: { open: false, isNew: true, username: '', role: 'viewer', password: '', disabled: false, busy: false, error: '' } },
        backupsState: { loading: false, items: [], busyFile: '' },
        restorePicker: { open: false, app: null, items: [], selected: '', server: null },
        versionPicker: { open: false, loading: false, error: '', items: [], selected: '' },
        apiDocs: { open: false },
        checkingOne: {},
        autoCfg: { enabled: false, time: '03:30' },
        srv: { list: [], loaded: false, statusBusy: false, form: { open: false, id: '', name: '', url: '', token: '', verify_tls: true }, test: null, busy: false, error: '' },
        remote: { id: '', loading: false, data: null, error: '', busy: '', checking: false, q: '' },
        remoteJob: { open: false, server: null, app: '', id: '', status: '', log: '', result: {}, error: '' },
        tokenState: { loading: false, items: [], loaded: false, form: { open: false, name: '', scope: 'read', days: 90, ips: '' }, created: '', busy: false, error: '', examples: false },
        dataFolders: { open: false, mode: 'list', folder: null, newPath: '', check: null, busy: false, error: '' },
        dataSetup: { open: false, step: 'intro', status: null, manualPath: '', busy: false, error: '', candidates: [], selected: [], elapsed: 0, source: '' },
        composeHint: { open: false, app: null, loading: false, busy: false, preview: null, folder: '', yaml: '', log: '', error: '', done: false },
        wp: { supported: false, secure: false, ios: false, standalone: false, perm: 'default', publicKey: '', devices: [], thisEp: '', name: '', busy: false, msg: '', ok: true, showHttps: false },
        notifyState: { loading: false, channels: [], settings: { quiet_enabled: false, quiet_start: '22:00', quiet_end: '07:00', disk_pct: 90, lang: 'vi' }, events: [], critical: [], edit: null, busy: false, msg: '', ok: true, testing: '' },
        apiStatus: { loading: false, sources: [], logins: [], form: { registry: 'docker.io', custom: '', username: '', token: '' }, busy: false, msg: '', ok: true },
        runCmd: { open: false, app: null, text: '', loading: false, error: '' },
        dupPopup: { open: false, loading: false, busy: false, app: null, composePath: '', files: [] },
        updateAllExcluded: [],
        updateAllPicker: { open: false, selected: [], saving: false },
        tagMenu: { open: false, loading: false, items: [], error: '', image: '' },
        restoreRun: { open: false, running: false, title: '', version: '', icon: '', status: '', message: '', log: [], elapsed: 0, timer: null, showLog: false, shown: 0, tick: 0, runId: 0 },
        histOpen: {},
        histData: {},
        histTotalOpen: false,
        filterTabs: [
          { id: 'all', labelKey: 'all' },
          { id: 'updates', labelKey: 'tabUpdates' },
          { id: 'running', labelKey: 'tabRunning' },
          { id: 'stopped', labelKey: 'tabStopped' },
          { id: 'casaos', labelKey: 'tabCasaos' },
          { id: 'docker', labelKey: 'tabDocker' },
        ],

        // i18nRev: đổi khi tải xong file ngôn ngữ -> Alpine vẽ lại các chữ
        t(key) { this.i18nRev; const d = dict[this.lang]; return (d && d[key]) || dict.en[key] || key; },
        tf(key, vars = {}) { let s = this.t(key); for (const [k, v] of Object.entries(vars)) s = s.split('{' + k + '}').join(v ?? ''); return s; },
        _langInfo(code) { return (window.AMP_LANGS || []).find(l => l.code === code) || { code, name: code, english: code, locale: code, coverage: 100 }; },
        langName(code) { return this._langInfo(code).name; },
        locale() { return this._langInfo(this.lang).locale || 'en-US'; },
        langs() {
          return (window.AMP_LANGS || []).map(l => ({ id: l.code, code: l.code.toUpperCase(), name: l.name, sub: l.code === this.lang ? l.english : (dict[this.lang]?.['lang_' + l.code] || l.english), coverage: l.coverage, draft: l.draft }));
        },
        async ensureLang(code) {
          if (dict[code]) return true;
          const j = await window.AMP_loadLang?.(code);
          if (j) this.i18nRev++;
          return !!j;
        },

        get showUpdateBanner() {
          if (this.summary.updates <= 0) return false;
          const currentKey = `${this.summary.updates}:${this.lastChecked}`;
          return this.bannerDismissKey !== currentKey;
        },

        dismissUpdateBanner() {
          const currentKey = `${this.summary.updates}:${this.lastChecked}`;
          this.bannerDismissKey = currentKey;
          localStorage.setItem('amp_banner_dismissed', currentKey);
        },

        askConfirm({ tone = 'primary', title, message, confirmLabel, onConfirm }) {
          this.confirmModal = { open: true, tone, title, message, confirmLabel, onConfirm };
        },

        closeConfirm() { this.confirmModal.open = false; this.confirmModal.onConfirm = null; },

        runConfirmedAction() {
          const fn = this.confirmModal.onConfirm;
          this.closeConfirm();
          if (typeof fn === 'function') fn();
        },

        confirmStop(app) {
          this.askConfirm({
            tone: 'danger', title: this.t('confirmStopTitle'),
            message: `"${app.title}" ${this.t('confirmStopMsg')}`,
            confirmLabel: this.t('stop'), onConfirm: () => this.runAction(app, 'stop')
          });
        },

        confirmRestart(app) {
          this.askConfirm({
            tone: 'primary', title: this.t('confirmRestartTitle'),
            message: `"${app.title}" ${this.t('confirmRestartMsg')}`,
            confirmLabel: this.t('restart'), onConfirm: () => this.runAction(app, 'restart')
          });
        },

        confirmAppUpdate() {
          if (this.updateBusy()) { this.showUpdateBusy(); return; }
          const app = this.updateModal.app;
          if (!app) return;
          const extra = app.target_tag
            ? this.tf('bumpTagExtra', { tag: app.target_tag })
            : '';
          this.askConfirm({
            tone: app.raw_has_update ? 'update' : 'primary',
            title: this.t('confirmUpdateTitle'),
            message: `${this.t('confirmUpdateMsg')} "${app.title}"${extra}?`,
            confirmLabel: app.raw_has_update ? this.t('updateNow') : this.t('forcePull'),
            onConfirm: () => this.startAppUpdate()
          });
        },

        get selfApp() { return this.apps.find(a => a.is_self) || null; },

        // App có bản cập nhật & cập nhật được; và phần được chọn cho "Cập nhật tất cả"
        get updatableApps() { return this.apps.filter(a => a.has_update && a.can_update); },
        get updateAllTargets() { return this.updatableApps.filter(a => !this.updateAllExcluded.includes(a.name)); },

        confirmBatchUpdate() {
          if (this.updateBusy()) { this.showUpdateBusy(); return; }
          const n = this.updateAllTargets.length, total = this.updatableApps.length;
          if (!n) { this.openUpdateAllPicker(); return; }
          const skipped = total - n;
          this.askConfirm({
            tone: 'update', title: this.t('confirmBatchTitle'),
            message: `${n} ${this.t('confirmBatchMsg')}` + (skipped ? ` ${this.t('updateAllSkippedNote').replace('{n}', skipped)}` : ''),
            confirmLabel: `${this.t('updateAll')} (${n})`,
            onConfirm: () => this.startBatchUpdate()
          });
        },

        openUpdateAllPicker() {
          this.updateAllPicker = {
            open: true, saving: false,
            selected: this.updatableApps.filter(a => !this.updateAllExcluded.includes(a.name)).map(a => a.name)
          };
        },

        toggleUpdateAllPick(name) {
          const s = this.updateAllPicker.selected;
          this.updateAllPicker.selected = s.includes(name) ? s.filter(x => x !== name) : [...s, name];
        },

        async saveUpdateAllPicker() {
          const p = this.updateAllPicker;
          // Loại trừ = app có update bị bỏ chọn + app đã loại trừ trước đó hiện không có update (giữ lựa chọn cũ)
          const visible = this.updatableApps.map(a => a.name);
          const names = [...visible.filter(n => !p.selected.includes(n)),
                         ...this.updateAllExcluded.filter(n => !visible.includes(n))];
          p.saving = true;
          try {
            const { res, data } = await this._postJson('/api/update-all/excluded', { names });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.updateAllExcluded = data.excluded || [];
            p.open = false;
          } catch (err) { this.showToast(err.message); }
          finally { p.saving = false; }
        },

        confirmRollback(filename) {
          this.askConfirm({
            tone: 'update', title: this.t('confirmRollbackTitle'),
            message: `${filename} — ${this.t('confirmRollbackMsg')}`,
            confirmLabel: this.t('rollbackBtn'), onConfirm: () => this.rollbackCompose(filename)
          });
        },

        confirmPrune() {
          this.askConfirm({
            tone: 'update', title: this.t('confirmPruneTitle'),
            message: this.t('confirmPruneMsg'),
            confirmLabel: this.t('pruneNowBtn'), onConfirm: () => this.runPrune()
          });
        },

  };
});
