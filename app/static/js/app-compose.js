/* AppManager Pro — phần app-compose.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // ---------------- Edit App (Visual UI <-> YAML) ----------------
        async openRunCommand(app) {
          const r = this.runCmd;
          Object.assign(r, { open: true, app, text: '', loading: true, error: '' });
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(app.name)}/run-command`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            r.text = data.command;
          } catch (err) { r.error = err.message; }
          finally { r.loading = false; }
        },

        // ---------------- App không dùng được compose: lý do + khắc phục / chuyển sang compose ----------------
        async openComposeHint(app) {
          const h = this.composeHint;
          Object.assign(h, { open: true, app, loading: false, busy: false, preview: null, folder: '', yaml: '', log: '', error: '', done: false });
          if (app.compose_issue !== 'not_compose') return;
          h.loading = true;
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(app.name)}/compose-convert`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            h.preview = data; h.folder = data.folder; h.yaml = data.yaml;
          } catch (err) { h.error = err.message; }
          finally { h.loading = false; }
        },

        composeHintSnippet() {
          const m = this.composeHint.app?.compose_mount || '';
          return m ? `    volumes:\n      - ${m}:${m}` : '';
        },

        confirmConvertCompose() {
          const h = this.composeHint;
          this.askConfirm({
            tone: 'update', title: this.t('convertConfirmTitle'),
            message: `${h.app.title} → ${h.folder}/docker-compose.yml. ${this.t('convertConfirmMsg')}`,
            confirmLabel: this.t('convertToCompose'), onConfirm: () => this.runConvertCompose()
          });
        },

        async runConvertCompose() {
          const h = this.composeHint;
          h.busy = true; h.error = ''; h.log = this.t('converting') + '\n';
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(h.app.name)}/compose-convert`, { folder: h.folder, yaml: h.yaml });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            h.log = data.log || '';
            if (data.ok) { h.done = true; this.showToast(this.t('convertDone')); this.loadApps(); }
            else h.error = data.error || 'Failed';
          } catch (err) { h.error = err.message; }
          finally { h.busy = false; }
        },

        openDataSetupManual(path) {
          this.openDataSetup().then(() => {
            if (path) this.dataSetup.manualPath = path;
            this.dataSetup.step = 'manual';
          });
        },

        // ---------------- Thiết lập thư mục Data App (người dùng mới) ----------------
        async checkDataSetup() {
          try {
            const res = await fetch('/api/setup/data-status');
            if (!res.ok) return;
            const st = await res.json();
            this.dataSetup.status = st;
            if (st.prompt) this.openDataSetup(st);
          } catch (_) {}
        },

        async openDataSetup(st = null) {
          const d = this.dataSetup;
          Object.assign(d, { open: true, step: 'intro', error: '', candidates: [], selected: [], busy: false, elapsed: 0, source: '' });
          if (!st) {
            try { const res = await fetch('/api/setup/data-status'); if (res.ok) d.status = await res.json(); } catch (_) {}
          } else d.status = st;
          if (!d.manualPath) d.manualPath = (d.status?.mounted || []).length ? '' : '/DATA/AppData';
        },

        async dismissDataSetup() {
          this.dataSetup.open = false;
          this._scanPoll && clearTimeout(this._scanPoll);
          try { await this._postJson('/api/setup/data-dismiss', { dismissed: true }); } catch (_) {}
        },

        async checkManualPath() {
          const d = this.dataSetup;
          d.busy = true; d.error = '';
          try {
            const { res, data } = await this._postJson('/api/setup/data-check', { path: d.manualPath });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            d.candidates = [{ path: data.path, count: data.count, apps: data.apps || [], mounted: data.mounted, running: 0 }];
            d.selected = data.mounted ? [] : [data.path];
            d.source = 'manual'; d.step = 'results';
          } catch (err) { d.error = err.message; }
          finally { d.busy = false; }
        },

        async startDataScan() {
          const d = this.dataSetup;
          d.step = 'scan'; d.error = ''; d.elapsed = 0; d.busy = true;
          try {
            const { res, data } = await this._postJson('/api/setup/data-scan?mode=deep', {});
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this._pollDataScan();
          } catch (err) { d.error = err.message; d.busy = false; }
        },

        async _pollDataScan() {
          const d = this.dataSetup;
          if (!d.open || d.step !== 'scan') return;
          try {
            const res = await fetch('/api/setup/data-scan');
            const st = await res.json();
            d.elapsed = st.elapsed || 0;
            if (!st.running) {
              d.busy = false;
              if (st.error && !(st.candidates || []).length) {
                // Quét sâu lỗi -> vẫn dùng kết quả nhanh từ nhãn Docker
                const q = await this._postJson('/api/setup/data-scan?mode=quick', {});
                d.candidates = q.data.candidates || [];
                d.error = st.error;
              } else d.candidates = st.candidates || [];
              d.selected = d.candidates.filter(c => !c.mounted && (c.running || 0) > 0).map(c => c.path);
              d.source = 'scan'; d.step = 'results';
              return;
            }
          } catch (_) {}
          this._scanPoll = setTimeout(() => this._pollDataScan(), 2000);
        },

        toggleDataPath(c) {
          if (c.mounted) return;
          const sel = this.dataSetup.selected;
          const i = sel.indexOf(c.path);
          if (i >= 0) sel.splice(i, 1); else sel.push(c.path);
        },

        dataComposeSnippet() {
          return this.dataSetup.selected.map(p => `      - ${p}:${p}`).join('\n');
        },

        confirmApplyDataPaths() {
          const d = this.dataSetup;
          if (!d.selected.length) return;
          this.askConfirm({
            tone: 'update', title: this.t('dataApplyTitle'),
            message: `${d.selected.join(', ')} — ${this.t('dataApplyMsg')}`,
            confirmLabel: this.t('dataApplyBtn'), onConfirm: () => this.applyDataPaths()
          });
        },

        async applyDataPaths() {
          const d = this.dataSetup;
          d.busy = true; d.error = '';
          try {
            const { res, data } = await this._postJson('/api/setup/data-apply', { paths: d.selected });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            d.open = false;
            this._waitAndReload();
          } catch (err) { d.error = err.message; d.busy = false; }
        },

        // ---------------- Quản lý thư mục dữ liệu đã thêm (Cài đặt → Bộ nhớ) ----------------
        dataFolderSummary() {
          const st = this.dataSetup.status;
          const f = st?.folders || [];
          if (!f.length) return this.t('dataNoneMounted');
          let txt = this.t('dataFoldersCount').replace('{n}', f.length).replace('{a}', st.total_apps || 0);
          if (st.missing_count) txt += ' · ' + this.t('dataFoldersMissing').replace('{n}', st.missing_count);
          return txt;
        },

        async refreshDataStatus() {
          try { const res = await fetch('/api/setup/data-status'); if (res.ok) this.dataSetup.status = await res.json(); } catch (_) {}
        },

        async openDataFolders(mode = 'list') {
          Object.assign(this.dataFolders, { open: true, mode, folder: null, newPath: '', check: null, busy: true, error: '' });
          await this.refreshDataStatus();
          this.dataFolders.busy = false;
        },

        dataFolderEdit(f) {
          Object.assign(this.dataFolders, { mode: 'edit', folder: f, newPath: f.path, check: null, error: '' });
        },

        dataFolderRemove(f) {
          Object.assign(this.dataFolders, { mode: 'remove', folder: f, check: null, error: '' });
        },

        dataFolderAdd() {
          Object.assign(this.dataFolders, { mode: 'add', folder: null, newPath: '', check: null, error: '' });
        },

        async dataFolderCheck() {
          const d = this.dataFolders;
          d.busy = true; d.error = ''; d.check = null;
          try {
            const { res, data } = await this._postJson('/api/setup/data-check', { path: d.newPath });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            if (d.mode === 'edit' && data.path === d.folder.path) throw new Error(this.t('dataFolderSame'));
            if (d.mode === 'add' && data.mounted) throw new Error(this.t('dfAlreadyAdded'));
            d.check = data;
          } catch (err) { d.error = err.message; }
          finally { d.busy = false; }
        },

        // Các app nằm trong thư mục cũ mà thư mục mới không chứa -> AppManager không đọc được compose nữa
        dataFolderLostApps() {
          const d = this.dataFolders;
          if (!d.folder) return [];
          const kept = new Set(d.mode === 'edit' && d.check ? (d.check.covers_apps || []) : []);
          return (d.folder.apps || []).filter(n => !kept.has(n));
        },

        dataFolderPlan() {
          const d = this.dataFolders, f = d.folder;
          if (d.mode === 'add') {
            if (!d.check) return [];
            const n = (d.check.covers_apps || []).length;
            return [
              { tone: 'ok', text: this.t('dfPlanAdd').replace('{p}', d.check.path) },
              { tone: 'info', text: this.t('dfPlanFound').replace('{n}', d.check.count ?? 0) },
              ...(n ? [{ tone: 'ok', text: this.t('dfPlanGain').replace('{n}', n).replace('{apps}', d.check.covers_apps.slice(0, 8).join(', ') + (n > 8 ? '…' : '')) }] : []),
              { tone: 'info', text: this.t('dfPlanNoDelete') },
              { tone: 'warn', text: this.t('dfPlanRestart') },
            ];
          }
          if (!f) return [];
          const plan = [];
          if (d.mode === 'edit') {
            plan.push({ tone: 'ok', text: this.t('dfPlanAdd').replace('{p}', d.check?.path || d.newPath) });
            plan.push({ tone: 'info', text: this.t('dfPlanFound').replace('{n}', d.check?.count ?? 0) });
          }
          plan.push({ tone: 'danger', text: this.t('dfPlanRemove').replace('{p}', f.path) });
          const lost = this.dataFolderLostApps();
          if (lost.length) plan.push({ tone: 'warn', text: this.t('dfPlanLost').replace('{n}', lost.length).replace('{apps}', lost.slice(0, 8).join(', ') + (lost.length > 8 ? '…' : '')) });
          if (f.backup_root) plan.push({ tone: 'warn', text: this.t('dfPlanBackup') });
          plan.push({ tone: 'info', text: this.t('dfPlanNoDelete') });
          plan.push({ tone: 'warn', text: this.t('dfPlanRestart') });
          return plan;
        },

        confirmDataFolderChange() {
          const d = this.dataFolders;
          if (d.mode === 'add') {
            this.askConfirm({ tone: 'update', title: this.t('dfAddTitle'), message: d.check.path, confirmLabel: this.t('dfAddBtn'), onConfirm: () => this.applyDataFolderChange() });
            return;
          }
          const edit = d.mode === 'edit';
          this.askConfirm({
            tone: edit ? 'update' : 'danger',
            title: this.t(edit ? 'dfEditTitle' : 'dfRemoveTitle'),
            message: edit ? `${d.folder.path} → ${d.check.path}` : d.folder.path,
            confirmLabel: this.t(edit ? 'dfSaveBtn' : 'dfRemoveBtn'),
            onConfirm: () => this.applyDataFolderChange()
          });
        },

        async applyDataFolderChange() {
          const d = this.dataFolders;
          d.busy = true; d.error = '';
          const body = d.mode === 'add' ? { remove: [], add: [d.check.path] } : { remove: [d.folder.path], add: d.mode === 'edit' ? [d.check.path] : [] };
          try {
            const { res, data } = await this._postJson('/api/setup/data-update', body);
            if (!res.ok) throw new Error(data.detail || 'Failed');
            d.open = false;
            this._waitAndReload();
          } catch (err) { d.error = err.message; d.busy = false; }
        },

        // Biểu tượng xám (đã Bỏ qua): popup với cảnh báo ban đầu + Gộp / Huỷ
        async openDupPopup(app) {
          const p = this.dupPopup;
          Object.assign(p, { open: true, loading: true, busy: false, app, composePath: app.compose_path || '', files: [] });
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(app.name)}/compose`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            p.composePath = data.compose_path || p.composePath;
            p.files = [...(data.other_compose_files || []), ...(data.skipped_compose_files || [])];
            if (!p.files.length) { p.open = false; app.dup_compose = 0; this.loadApps(); }
          } catch (err) { p.open = false; this.showToast(err.message); }
          finally { p.loading = false; }
        },

        async mergeFromPopup() {
          const p = this.dupPopup;
          if (!p.app) return;
          p.busy = true;
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(p.app.name)}/compose/duplicates`, { action: 'merge' });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.showToast(data.message || 'OK');
            const card = this.apps.find(a => a.name === p.app.name);
            if (card) card.dup_compose = 0;
            p.open = false;
            this.loadApps();
          } catch (err) { this.showToast(err.message); }
          finally { p.busy = false; }
        },

        confirmMergeDuplicates() {
          const m = this.editModal;
          this.askConfirm({
            tone: 'danger', title: this.t('dupMergeTitle'),
            message: `${m.composePath} → ${m.otherComposeFiles.join(', ')}. ${this.t('dupMergeMsg')}`,
            confirmLabel: this.t('dupMerge'), onConfirm: () => this.resolveDuplicates('merge')
          });
        },

        async resolveDuplicates(action) {
          const m = this.editModal;
          m.dupBusy = true;
          try {
            const { res, data } = await this._postJson(`/api/apps/${encodeURIComponent(m.app.name)}/compose/duplicates`, { action });
            if (!res.ok) throw new Error(data.detail || 'Failed');
            this.showToast(data.message || 'OK');
            // Merge: biểu tượng "nhiều file compose" trên thẻ mất ngay. Skip: biểu tượng vẫn còn (app vẫn có
            // nhiều file compose), chỉ chuyển sang dạng "đã bỏ qua"; danh sách được tải lại để đồng bộ với server
            const card = this.apps.find(a => a.name === m.app.name);
            for (const a of [card, m.app]) {
              if (!a) continue;
              if (action === 'merge') a.dup_compose = 0; else a.dup_skipped = true;
            }
            await this._loadCompose(m.app.name, m.lastService);
            this.loadApps();
          } catch (err) { this.showToast(err.message); }
          finally { m.dupBusy = false; }
        },

        async openEditModal(app) {
          this.tagMenu = { open: false, loading: false, items: [], error: '', image: '' };
          this.editModal = {
            open: true, loading: true, saving: false, tab: 'ui',
            app, composePath: '', runMode: false, rawYaml: '', ui: null, otherComposeFiles: [], skippedComposeFiles: [], dupBusy: false, lastService: '', yamlTouched: false,
            backups: [], feedback: '', feedbackOk: true, feedbackLogs: '',
            sec: { container: true, ports: true, volumes: false, env: false, casaos: false }
          };
          await this._loadCompose(app.name);
        },

        async _loadCompose(name, service) {
          this.editModal.loading = true;
          try {
            const q = service ? `?service=${encodeURIComponent(service)}` : '';
            const res = await fetch(`/api/apps/${encodeURIComponent(name)}/compose${q}`);
            if (res.status === 401) { window.location.href = '/login'; return; }
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Cannot load docker-compose.yml');
            this.editModal.composePath = data.compose_path || '';
            this.editModal.runMode = !!data.run_mode;
            this.editModal.otherComposeFiles = data.other_compose_files || [];
            this.editModal.skippedComposeFiles = data.skipped_compose_files || [];
            this.editModal.rawYaml = data.raw_yaml || '';
            this.editModal.ui = data.ui || null;
            this.editModal.lastService = data.ui?.selected_service || '';
            this.editModal.backups = data.backups || [];
            this.editModal.yamlTouched = false;
            if (!data.ui) this.editModal.tab = 'yaml';
          } catch (err) {
            this.editModal.feedbackOk = false;
            this.editModal.feedback = err.message;
            this.editModal.tab = 'yaml';
          } finally {
            this.editModal.loading = false;
          }
        },

        closeEditModal() {
          if (this.editModal.saving) return;
          this.editModal.open = false;
        },

        // UI -> YAML (giữ nguyên comment & x-casaos nhờ ruamel.yaml)
        async _syncUiToYaml() {
          const m = this.editModal;
          if (!m.ui) return true;
          const { res, data } = await this._postJson(
            `/api/apps/${encodeURIComponent(m.app.name)}/compose/to-yaml`,
            { base_yaml: m.rawYaml, ui: JSON.parse(JSON.stringify(m.ui)) }
          );
          if (!res.ok) {
            m.feedbackOk = false; m.feedback = data.detail || 'Cannot convert UI to YAML';
            return false;
          }
          m.rawYaml = data.raw_yaml;
          return true;
        },

        // YAML -> UI
        async _syncYamlToUi() {
          const m = this.editModal;
          const { res, data } = await this._postJson(
            `/api/apps/${encodeURIComponent(m.app.name)}/compose/to-ui`,
            { raw_yaml: m.rawYaml, selected_service: m.lastService || m.ui?.selected_service || null }
          );
          if (!res.ok) {
            m.feedbackOk = false; m.feedback = data.detail || 'Invalid YAML';
            return false;
          }
          m.ui = data.ui;
          m.lastService = data.ui?.selected_service || '';
          m.yamlTouched = false;
          return true;
        },

        async switchEditTab(next) {
          const m = this.editModal;
          if (next === m.tab || m.loading) return;
          m.feedback = '';

          if (m.tab === 'ui' && next !== 'ui') {
            if (!(await this._syncUiToYaml())) return;
          }
          if (m.tab === 'yaml') m.yamlTouched = true;
          if (next === 'ui' && (m.yamlTouched || !m.ui)) {
            if (!(await this._syncYamlToUi())) return;
          }
          m.tab = next;
        },

        async reloadServiceUi() {
          const m = this.editModal;
          if (!m.ui) return;
          const target = m.ui.selected_service;
          const prev = m.lastService || target;
          m.feedback = '';
          try {
            if (prev !== target) {
              // Lưu lại thay đổi của service cũ vào YAML trước khi chuyển sang service mới
              const snapshot = JSON.parse(JSON.stringify(m.ui));
              snapshot.selected_service = prev;
              const { res, data } = await this._postJson(
                `/api/apps/${encodeURIComponent(m.app.name)}/compose/to-yaml`,
                { base_yaml: m.rawYaml, ui: snapshot }
              );
              if (!res.ok) throw new Error(data.detail || 'Cannot convert UI to YAML');
              m.rawYaml = data.raw_yaml;
            }
            const { res: r2, data: d2 } = await this._postJson(
              `/api/apps/${encodeURIComponent(m.app.name)}/compose/to-ui`,
              { raw_yaml: m.rawYaml, selected_service: target }
            );
            if (!r2.ok) throw new Error(d2.detail || 'Invalid YAML');
            m.ui = d2.ui;
            m.lastService = d2.ui?.selected_service || '';
          } catch (err) {
            m.feedbackOk = false; m.feedback = err.message;
          }
        },

        async validateCompose() {
          const m = this.editModal;
          m.feedback = '';
          if (m.tab === 'ui' && !(await this._syncUiToYaml())) return;
          m.saving = true;
          try {
            const { res, data } = await this._postJson(
              `/api/apps/${encodeURIComponent(m.app.name)}/compose/validate`,
              { raw_yaml: m.rawYaml }
            );
            m.feedbackOk = !!data.ok;
            m.feedback = data.message || data.detail || (res.ok ? '' : 'Validation failed');
            this._lintFromCheck('editModal', data);
          } catch (err) {
            m.feedbackOk = false; m.feedback = err.message;
          } finally {
            m.saving = false;
          }
        },

        async applyCompose() {
          const m = this.editModal;
          m.feedback = '';
          if (m.tab === 'ui' && !(await this._syncUiToYaml())) return;
          m.saving = true;
          const stopProgress = this._pollApplyProgress(m.app.name);
          try {
            const { res, data } = await this._postJson(
              `/api/apps/${encodeURIComponent(m.app.name)}/compose/apply`,
              { raw_yaml: m.rawYaml }
            );
            stopProgress();
            m.feedbackLogs = '';
            if (!res.ok) {
              m.feedbackLogs = data.logs || '';
              if (data.backups) m.backups = data.backups;
              if (data.logs) this.loadApps();  // compose cũ đã được trả lại -> làm mới trạng thái app
              throw new Error(data.detail || 'Apply failed');
            }
            if (data.backups) m.backups = data.backups;
            m.feedbackOk = true;
            m.feedback = this.t('configAppliedToast');
            this.showToast(m.feedback);
            if (data.self_update) { this._waitAndReload(); return; }
            await this.loadApps();
            const fresh = this.apps.find(a => a.name === m.app.name);
            if (fresh) m.app = fresh;
            await this._loadCompose(m.app.name, m.lastService);
            m.feedbackOk = true;
            m.feedback = this.t('configAppliedToast');
            if (data.watching) this._startComposeWatch(m.app, data.watching);
          } catch (err) {
            m.feedbackOk = false; m.feedback = err.message;
          } finally {
            stopProgress();
            m.saving = false;
          }
        },

        // Tiến trình kiểm tra trong lúc chờ POST /compose/apply (mỗi giây) -> editModal.progress
        _pollApplyProgress(name) {
          const m = this.editModal;
          let stop = false;
          m.progress = null;
          const tick = async () => {
            if (stop) return;
            try {
              const r = await fetch(`/api/apps/${encodeURIComponent(name)}/compose/apply-status`);
              const d = r.ok ? await r.json() : null;
              if (!stop && d && (d.phase === 'apply' || d.phase === 'check')) m.progress = d;
            } catch (_) {}
            if (!stop) setTimeout(tick, 1000);
          };
          setTimeout(tick, 400);
          return () => { stop = true; m.progress = null; };
        },

        applyProgressText() {
          const p = this.editModal.progress;
          if (!p || p.phase !== 'check' || !p.total) return this.t('applyingCompose');
          return this.tf(p.hc ? 'composeCheckingHc' : 'composeChecking', { s: Math.min(p.waited, p.total), t: p.total });
        },

        // Sau khi báo "Đã lưu": AppManager còn theo dõi app ở nền. Hỏi trạng thái mỗi 3 s tới khi xong.
        _startComposeWatch(app, seconds) {
          const name = app.name;
          if (this.composeWatch[name]) return;
          this.composeWatch[name] = { remaining: seconds, title: app.title || name };
          const tick = async () => {
            let d = null;
            try {
              const r = await fetch(`/api/apps/${encodeURIComponent(name)}/compose/apply-status`);
              d = r.ok ? await r.json() : null;
            } catch (_) {}
            const w = this.composeWatch[name];
            if (!w) return;
            if (d && (d.phase === 'watch' || d.phase === 'restoring')) {
              w.remaining = d.remaining ?? w.remaining;
              w.restoring = d.phase === 'restoring';
              setTimeout(tick, 3000);
              return;
            }
            if (!d) { w.fails = (w.fails || 0) + 1; if (w.fails < 20) setTimeout(tick, 3000); else delete this.composeWatch[name]; return; }
            delete this.composeWatch[name];
            const m = this.editModal;
            const here = m.open && m.app && m.app.name === name && !m.saving;
            if (d.phase === 'rolled_back' || d.phase === 'failed') {
              this.showToast(this.tf(d.phase === 'rolled_back' ? 'composeWatchRolledBack' : 'composeWatchFailed', { app: w.title }));
              this.loadApps();
              if (here) {
                await this._loadCompose(name, m.lastService);
                m.feedbackOk = false; m.feedbackLogs = d.logs || '';
                m.feedback = d.phase === 'rolled_back' ? this.tf('composeWatchRolledBackMsg', { reason: d.reason || '' }) : (d.message || '');
              }
            } else if (d.phase === 'ok' && here && m.feedbackOk) {
              m.feedback = this.t('composeWatchOk');
            }
          };
          setTimeout(tick, 3000);
        },

        async rollbackCompose(filename) {
          const m = this.editModal;
          m.feedback = '';
          m.saving = true;
          try {
            const { res, data } = await this._postJson(
              `/api/apps/${encodeURIComponent(m.app.name)}/compose/rollback`,
              { filename }
            );
            if (!res.ok) throw new Error(data.detail || 'Rollback failed');
            this.showToast(this.t('configRestoredToast'));
            if (data.self_update) { this._waitAndReload(); return; }
            await this.loadApps();
            await this._loadCompose(m.app.name, m.lastService);
            m.tab = 'ui';
            m.feedbackOk = true;
            m.feedback = this.tf('restoredFromToast', { file: filename });
            if (data.watching) this._startComposeWatch(m.app, data.watching);
          } catch (err) {
            m.feedbackOk = false; m.feedback = err.message;
          } finally {
            m.saving = false;
          }
        },

        // ---------------- Smart Uninstall ----------------
        async openUninstallModal(app) {
          this.uninstallModal = {
            open: true, running: false, app,
            removeCompose: true, removeImages: false, removeAppdata: false,
            confirmName: '', error: '', check: null, imageChoice: 'keep', resultLogs: ''
          };
          // Những gì bị ảnh hưởng: app khác dùng chung image / AppData, stack nhiều service
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(app.name)}/uninstall-check`);
            if (res.ok) this.uninstallModal.check = await res.json();
          } catch (_) {}
        },

        // Danh sách việc sẽ làm + ảnh hưởng (hiện trong cửa sổ gỡ trước khi bấm)
        uninstallPlan() {
          const u = this.uninstallModal, c = u.check || {}, a = u.app || {};
          const out = [], tf = (k, o) => this.tf(k, o);
          const users = c.image_users || [], names = users.map(x => x.name).join(', ');
          out.push({ tone: 'danger', text: tf('upStop', { name: a.name }) });
          if ((c.stack_others || []).length) out.push({ tone: 'info', text: tf('upStackOthers', { n: c.stack_others.length, project: c.project, list: c.stack_others.join(', ') }) });
          if (a.source === 'casaos') out.push(u.removeCompose
            ? { tone: 'warn', text: tf('upCasaDelete') }
            : { tone: 'ok', text: tf('upCasaKeep') });
          if (!u.removeImages) out.push({ tone: 'ok', text: tf('upImageKeep', { image: c.image || '' }) });
          else if (!users.length) out.push({ tone: 'warn', text: tf('upImageDelete', { image: c.image || '' }) });
          else if (u.imageChoice === 'keep') out.push({ tone: 'ok', text: tf('upImageKeepUsed', { list: names }) });
          else out.push({ tone: 'danger', text: tf('upImageRemoveUsers', { list: names }) });
          // Máy chủ chỉ xoá thư mục của riêng app (appdata_delete), và giữ lại khi app khác đang dùng.
          const dataDirs = (c.appdata_delete || [a.appdata_path]).join(', ');
          if (a.appdata_path) out.push(!u.removeAppdata ? { tone: 'ok', text: tf('upDataKeep', { path: a.appdata_path }) }
            : !dataDirs ? { tone: 'ok', text: tf('upDataNone', { path: a.appdata_path }) }
            : (c.appdata_users || []).length ? { tone: 'ok', text: tf('upDataShared', { path: dataDirs, list: c.appdata_users.join(', ') }) }
            : { tone: 'danger', text: tf('upDataDelete', { path: dataDirs }) });
          out.push({ tone: 'info', text: tf('upBackupsKept') });
          return out;
        },

        requestUninstall() {
          const u = this.uninstallModal, users = (u.check?.image_users || []);
          const risky = u.removeAppdata || (u.removeImages && users.length && u.imageChoice === 'remove');
          if (!risky) return this.confirmUninstall();
          this.askConfirm({
            tone: 'danger', title: this.t('uninstallConfirmTitle').replace('{app}', u.app.title),
            message: this.uninstallPlan().filter(x => x.tone === 'danger').map(x => '• ' + x.text).join('\n'),
            confirmLabel: this.t('confirmUninstall'), onConfirm: () => this.confirmUninstall()
          });
        },

        async confirmUninstall() {
          const u = this.uninstallModal;
          if (!u.app || u.running) return;
          u.running = true; u.error = '';
          try {
            const { res, data } = await this._postJson(
              `/api/apps/${encodeURIComponent(u.app.name)}/uninstall`,
              {
                remove_compose: u.removeCompose, remove_images: u.removeImages,
                remove_appdata: u.removeAppdata, confirm_name: u.confirmName,
                remove_image_users: (u.removeImages && u.imageChoice === 'remove') ? (u.check?.image_users || []).map(x => x.name) : []
              }
            );
            if (!res.ok) throw new Error(data.detail || 'Uninstall failed');
            const title = u.app.title;
            this.showToast(this.tf('uninstalledToast', { title }));
            // Hiện kết quả từng bước (vd image được giữ vì app khác đang dùng) thay vì đóng ngay
            u.resultLogs = data.logs || '';
            if (!u.resultLogs) u.open = false;
            await this.loadApps();
          } catch (err) {
            u.error = err.message;
          } finally {
            u.running = false;
          }
        },

  };
});
