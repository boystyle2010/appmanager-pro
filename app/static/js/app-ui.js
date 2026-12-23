/* AppManager Pro — phần app-ui.js. Code bên trong giữ nguyên từ app.js. */
window.AMP_PARTS = window.AMP_PARTS || [];
window.AMP_PARTS.push(function (dict, gradients) {
  return {
        // ---------------- Giao diện ----------------
        uiOptions() {
          return {
            accent: [{ id: 'sky', c: '#38bdf8' }, { id: 'violet', c: '#8b5cf6' }, { id: 'pink', c: '#ec4899' }, { id: 'emerald', c: '#10b981' }, { id: 'amber', c: '#f59e0b' }],
            text: [{ id: 's', px: 12 }, { id: 'm', px: 15 }, { id: 'l', px: 18 }, { id: 'xl', px: 21 }],
            radius: ['round', 'soft', 'crisp'], icons: ['tint', 'solid', 'mono'],
            // ô mẫu dùng ĐÚNG độ bo áp dụng cho app (glass.css html[data-radius]): thẻ / nút
            radiusPx: { round: [26, 9999], soft: [16, 12], crisp: [9, 5] },
            appIcon: ['default', 'violet', 'pink', 'emerald', 'amber', 'graphite'],
          };
        },
        appIconSrc(v = this.ui.appIcon) { return v && v !== 'default' ? `/assets/icon-${v}.png` : '/assets/icon.png?v=2'; },
        applyUi() {
          const h = document.documentElement, u = this.ui;
          if (window.HOS_ZOOM) window.HOS_ZOOM(u.zoom === true);  // máy chủ màn hình chính: cho phép phóng to
          h.dataset.accent = (this.embedded && window.AMP_EMBED.accent) || u.accent || 'sky';
          if (u.text && u.text !== 'm') h.dataset.text = u.text; else delete h.dataset.text;
          if (u.radius && u.radius !== 'soft') h.dataset.radius = u.radius; else delete h.dataset.radius;
          if (window.AMP_GLASS) window.AMP_GLASS(u.blur, u.opacity);
          const src = this.appIconSrc();
          document.querySelectorAll('link[rel="icon"], link[rel="apple-touch-icon"]').forEach(l => { l.href = src; });
          const m = document.querySelector('link[rel="manifest"]');
          if (m) m.href = u.appIcon && u.appIcon !== 'default' ? `/manifest.json?icon=${u.appIcon}` : '/manifest.json';
        },
        setUi(k, v) { this.ui = { ...this.ui, [k]: v }; this.applyUi(); },
        // Chất liệu kính đang theo Home OS (nhúng trong Home OS): thanh trượt vẫn chỉnh được cho lúc mở riêng
        glassFollowsHomeOS() { return document.documentElement.dataset.glassSrc === 'homeos'; },
        sliderPct(v, min, max) { return ((+v - min) / (max - min) * 100) + '%'; },
        uiChanges() { return this.uiBase ? Object.keys(this.ui).filter(k => this.ui[k] !== this.uiBase[k]).length : 0; },
        uiSummary() {
          return [this.t('acc_' + this.ui.accent), this.t('txt_' + this.ui.text), this.t('rad_' + this.ui.radius)].join(' · ');
        },
        // Icon trên trang Cài đặt theo kiểu đã chọn: màu nhạt (mặc định) / nền đặc màu chủ đạo / đơn sắc
        iconCls(color) {
          if (this.ui.icons === 'solid') return 'bg-sky-500 border-sky-400/40 text-white';
          if (this.ui.icons === 'mono') return 'bg-white/[0.06] border-[var(--glass-border)] text-[var(--text-secondary)]';
          return color;
        },

        // ---------------- Nhúng trong Home OS ----------------
        _embedPost(type) {
          // Nội dung không có bí mật; khung cha có thể khác nguồn (nhúng trực tiếp qua EMBED_ORIGINS)
          try { window.parent.postMessage({ type, source: 'appmanager-pro' }, '*'); } catch (_) {}
        },
        leaveEmbed() { this._embedPost('homeos:close'); },
        // Nút Cập nhật ở Giới thiệu khi nhúng trong Home OS: AppManager vẫn tự làm mọi bước
        // (sao lưu, cập nhật, kiểm tra, tự quay về bản cũ); Home OS chỉ ra lệnh và hiện tiến trình.
        homeosUpdate() {
          this.hosUpd = { ...(this.hosUpd || {}), phase: 'running', percent: 2, label: '', error: '' };
          this._embedPost('homeos:update');
        },
        get viaHomeOS() { return this.embedded && !!this.hosUpd?.available; },

        setTheme(mode) {
          this.theme = mode; localStorage.setItem('amp_theme', mode);
          try { document.cookie = `amp_theme=${mode}; path=/; max-age=31536000; SameSite=Lax`; } catch (_) {}
          const isLight = mode === 'light';
          document.documentElement.classList.toggle('light', isLight);
          document.documentElement.classList.toggle('dark', !isLight);
          document.getElementById('meta-theme-color').setAttribute('content', isLight ? '#e5eef9' : '#090f1d');
        },

        showToast(msg) {
          this.toast.message = msg; this.toast.show = true;
          clearTimeout(this._toastTimer);
          this._toastTimer = setTimeout(() => { this.toast.show = false; }, 2800);
        },

        countForTab(tabId) { return tabId === 'all' ? this.summary.total : (this.summary[tabId] || 0); },

        get filteredApps() {
          const q = this.search.trim().toLowerCase();
          const list = this.apps.filter(a => {
            if (this.filter === 'updates' && !a.has_update) return false;
            if (this.filter === 'running' && a.status !== 'running') return false;
            if (this.filter === 'stopped' && a.status === 'running') return false;
            if (this.filter === 'casaos' && a.source !== 'casaos') return false;
            if (this.filter === 'docker' && a.source !== 'docker') return false;
            if (!q) return true;
            return a.title.toLowerCase().includes(q) || a.name.toLowerCase().includes(q) || a.image.toLowerCase().includes(q);
          });
          const byName = (x, y) => x.title.localeCompare(y.title, undefined, { sensitivity: 'base', numeric: true });
          const run = a => (a.status === 'running' ? 0 : 1);
          switch (this.sortMode) {
            case 'name_asc': return list.sort(byName);
            case 'name_desc': return list.sort((x, y) => byName(y, x));
            case 'running': return list.sort((x, y) => run(x) - run(y) || byName(x, y));
            case 'stopped': return list.sort((x, y) => run(y) - run(x) || byName(x, y));
            default: return list; // 'smart': thứ tự từ server (có cập nhật -> đang chạy -> CasaOS -> tên)
          }
        },

        setSort(mode) {
          this.sortMode = mode;
          this.sortMenuOpen = false;
          try { localStorage.setItem('amp_sort', mode); } catch (_) {}
        },

        buildWebUrl(app) {
          // Chỉ cho http/https và đường dẫn tương đối an toàn (chặn "javascript:" từ manifest lạ)
          const scheme = String(app.scheme || 'http').toLowerCase() === 'https' ? 'https' : 'http';
          const raw = String(app.index || '').replace(/[\s\u0000-\u001f]/g, '');
          const idx = raw.startsWith('/') && !raw.startsWith('//') ? raw : `/${raw.replace(/^\/+/, '')}`;
          const port = String(app.port_map || '').replace(/[^0-9]/g, '');
          return `${scheme}://${window.location.hostname}${port ? ':' + port : ''}${idx}`;
        },

        async loadApps() {
          this.loading = true;
          try {
            const res = await fetch('/api/apps');
            if (res.status === 401) { window.location.href = '/login'; return; }
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed to load apps');
            // Trang đang mở là của bản cũ (Safari giữ tab) -> tải lại 1 lần để có giao diện khớp với AppManager mới
            const pageBuild = document.querySelector('meta[name="amp-build"]')?.content || '';
            if (data.build && pageBuild && data.build !== pageBuild) {
              let tried = '';
              try { tried = sessionStorage.getItem('amp_reload_for') || ''; } catch (e) {}
              if (tried !== data.build) {
                try { sessionStorage.setItem('amp_reload_for', data.build); } catch (e) {}
                window.location.reload(); return;
              }
            }
            this.envMode = data.environment;
            this.summary = data.summary;
            this.updateAllExcluded = data.update_all_excluded || [];
            if (data.auto_update) this.autoCfg = data.auto_update;
            this.apps = data.apps;
            this._syncAppBadge();
            if (!this._vulnLoaded) { this._vulnLoaded = true; this.loadVulns(); }
            this.lastChecked = data.last_checked || '';
            this.checkingUpdates = !!data.checking_updates;
            if (this.embedded) this._embedPost('homeos:changed');  // Home OS làm mới huy hiệu cập nhật
            if (this.remote.id === '*' && this.remote.data) this._mergeLocal();
          } catch (err) { this.error = err.message; }
          finally { this.loading = false; }
        },

        // Số trên biểu tượng app ở màn hình chính (PWA, như App Store) = số app có bản cập nhật; 0 thì xoá số.
        _syncAppBadge() {
          try {
            if (!navigator.setAppBadge) return;
            const n = (this.apps || []).filter(a => a.has_update && !a.is_skipped).length;
            (n ? navigator.setAppBadge(n) : navigator.clearAppBadge()).catch(() => {});
          } catch (e) {}
        },

        async checkUpdates(silent = false) {
          this.checkingUpdates = true;
          if (!silent) {
            this.bannerDismissKey = '';
            localStorage.removeItem('amp_banner_dismissed');
          }
          try {
            const res = await fetch('/api/updates/check', { method: 'POST' });
            const body = await res.clone().json().catch(() => ({}));
            if (body.already_running) {
              if (!silent) this.showToast(this.t('checkAlreadyRunning'));
              await new Promise(r => setTimeout(r, 4000));
            }
            await this.loadApps();
            if (!silent && res.ok && !body.already_running) {
              const found = this.summary.updates;
              this.showToast(found > 0
                ? `${found} ${this.t('updatesAvailable')}`
                : this.t('allUpToDateToast'));
            }
          } catch (err) { if (!silent) this.error = err.message; }
          finally { this.checkingUpdates = false; }
        },

        openActionSheet(app) { this.actionSheet.app = app; this.actionSheet.open = true; },
        closeActionSheet() { this.actionSheet.open = false; },

        get liveJob() { return this.liveUpdate || this.updateModal; },

        // Có một lần cập nhật (1 app hoặc cập nhật tất cả) đang chạy: chỉ khoá nút cập nhật
        updateBusy() {
          return !!(this.batchModal && this.batchModal.running) || !!(this.liveUpdate && this.liveUpdate.updating);
        },

        showUpdateBusy() {
          const job = this.liveUpdate;
          const name = (job && job.updating) ? (job.app?.title || job.app?.name || '') : this.t('updateAll');
          this.showToast(this.tf('upd_bg_busy', { app: name }));
        },

        _blankUpdate(app) {
          return {
            open: true, loading: !!app, updating: false, checking: false, app: app || null,
            changelogHtml: '', changelogError: '', releaseTag: '', releaseUrl: '',
            autoUpdate: false, policy: null, policySaving: false, customRepo: '', showRepoInput: false,
            updateLogs: '', ws: null, preview: null,
            bg: false, bgResult: '', shown: 0, showLog: false, closed: false, tick: 0, run: 0, browse: true,
          };
        },

        async openUpdateModal(app) {
          const job = this.liveUpdate;
          // Đúng app đang (hoặc vừa) cập nhật: mở lại cửa sổ tiến trình, không tải đè changelog
          if (job && job.app && app && job.app.name === app.name && (job.updating || job.bgResult || job.updateLogs)) {
            this.updateModal = job;
            this.reopenBgUpdate();
            return;
          }
          // App khác: vẫn xem changelog. Việc cập nhật giữ chạy nền; không bắt đầu cập nhật mới.
          if (job && (job.updating || job.bgResult)) {
            if (this.updateModal === job) {
              job.open = false;
              if (job.updating) job.bg = true;
            }
            this.updateModal = this._blankUpdate(app);
            await this._fetchAppDetails(app.name, false);
            return;
          }
          const m = this.updateModal;
          m.browse = false;
          m.bg = false; m.bgResult = '';
          m.open = true; m.loading = true;
          m.updating = false; m.showRepoInput = false;
          m.updateLogs = ''; m.app = app; m.preview = null;
          m.showLog = false; m.closed = false;
          await this._fetchAppDetails(app.name, false);
        },

        // Mở/đóng nhật ký đầy đủ của một lần cập nhật trong tab Lịch sử
        async toggleHistoryLog(h) {
          if (this.historyLog.id === h.id) { this.historyLog = { id: null, text: '', loading: false }; return; }
          this.historyLog = { id: h.id, text: '', loading: true };
          try {
            const res = await fetch(`/api/history/${h.id}/log`);
            const data = await res.json();
            if (!res.ok) throw new Error(data.detail || 'Failed');
            if (this.historyLog.id === h.id) this.historyLog.text = data.log || this.t('noUpdateLog');
          } catch (err) {
            if (this.historyLog.id === h.id) this.historyLog.text = err.message;
          } finally {
            if (this.historyLog.id === h.id) this.historyLog.loading = false;
          }
        },

        // Markdown -> HTML an toàn. Thiếu thư viện (CDN/vendor hỏng) thì vẫn hiện chữ thô thay vì báo lỗi.
        _renderMarkdown(md) {
          if (window.marked && window.DOMPurify) {
            return window.DOMPurify.sanitize(window.marked.parse(md));
          }
          const esc = String(md).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
          return `<pre style="white-space:pre-wrap">${esc}</pre>`;
        },

        // Loại bỏ phần "SHA256 Checksums" (danh sách hash dài) khỏi release notes để hiện nội dung thay đổi thật
        _cleanChangelog(md) {
          const lines = String(md || '').split(/\r?\n/);
          const out = [];
          let skipping = false;
          const isHash = (l) => /[a-f0-9]{40,}/i.test(l);
          for (const line of lines) {
            const t = line.trim();
            if (/^[#>*_\s-]*(sha-?\d*\s*)?(sha-?256|sha-?512|md5)?\s*(checksums?|hashes|digests?)[\s:*_]*$/i.test(t) || /^[#>*_\s-]*sha-?(256|512)(\s*(sums?|checksums?|hashes))?[\s:*_]*$/i.test(t)) {
              skipping = true; continue;
            }
            if (skipping) {
              if (t === '' || t.startsWith('```') || t.startsWith('|') || isHash(t)) continue;
              skipping = false;
            }
            // Chỉ bỏ dòng CHỈ gồm mã hash (+ tên file); ghi chú có link commit vẫn giữ nguyên
            if (/^[\s`*>|-]*(?:[\w./+@-]+\s*[:=]?\s*)?`?(?:sha(?:256|512):)?[a-f0-9]{40,}`?(?:\s+\*?[\w./+@-]+)?[\s`|]*$/i.test(t)) continue;
            out.push(line);
          }
          return out.join('\n').replace(/\n{3,}/g, '\n\n').trim();
        },

        async _fetchAppDetails(name, refresh) {
          const modal = this.updateModal;
          modal.loading = true;
          try {
            const res = await fetch(`/api/apps/${encodeURIComponent(name)}/details?refresh=${refresh ? 'true' : 'false'}`);
            const data = await res.json();
            if (this.updateModal !== modal) return;
            if (!res.ok) throw new Error(data.detail || 'Failed');
            modal.app = data.app;
            modal.releaseTag = data.release_tag || '';
            modal.releaseUrl = data.release_url || '';
            modal.changelogError = data.changelog_error || '';
            modal.autoUpdate = !!data.pref?.auto_update;
            modal.policy = JSON.parse(JSON.stringify(data.app?.policy || { level: 'all', min_age_days: 0, days: [], time: '' }));
            modal.customRepo = data.pref?.custom_repo || data.app?.source_url || '';
            const cleaned = data.changelog ? this._cleanChangelog(data.changelog) : '';
            if (cleaned) {
              modal.changelogHtml = this._renderMarkdown(cleaned);
            } else if (data.changelog) {
              const msg = this.t('checksumOnlyNotes');
              modal.changelogHtml = `<p>${msg}</p>`;
            } else {
              modal.changelogHtml = '';
            }
            if (modal.changelogHtml) modal.showRepoInput = false;
          } catch (err) { if (this.updateModal === modal) this.showToast(err.message); }
          finally { if (this.updateModal === modal) modal.loading = false; }
        },

        async refreshSingleApp() {
          if (!this.updateModal.app || this.updateModal.checking) return;
          this.updateModal.checking = true;
          try {
            await this._fetchAppDetails(this.updateModal.app.name, true);
            await this.loadApps();
            const a = this.updateModal.app;
            this.showToast(a?.has_update ? this.t('checkOneNew').replace('{v}', a.remote_version || '') : this.t('checkOneLatest'));
          } finally { this.updateModal.checking = false; }
        },

  };
});
