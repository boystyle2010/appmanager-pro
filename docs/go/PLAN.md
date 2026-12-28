# Chuyển AppManager Pro sang Go — kế hoạch (bắt đầu ở phiên mới)

Chủ repo chốt 2026-12-18: OmniDrive và Home OS gần như xong → AppManager là app cuối cùng còn Python, chuyển sang Go
như OmniDrive (song song trên nhánh riêng, bản Python vẫn chạy trên `main` tới khi bản Go qua HẾT test).
Đọc kèm: `docs/go/TESTS.md` (kịch bản test mọi trường hợp), `CLAUDE.md` (kiến trúc hiện tại), `tests/docker/README.md`.

## 0. Bắt đầu phiên mới (đọc trước)
1. `git pull`, tạo / dùng nhánh **`go`** (image thử `:go`, KHÔNG đụng `latest`, không Release). Không push code Go vào `main`
   tới đợt 5.
2. Mỗi phiên làm **1–2 bước** trong mục 4, theo đúng thứ tự. Bước xong → đánh dấu `[x]` ở đây + ghi 1 dòng "Tiến độ" (mục 8).
3. Trước khi viết code một bước: viết / chạy test của bước đó trên **bản Python** trước (phải PASS) → rồi mới viết Go cho tới khi PASS.
   Test nào Python không qua: nếu là lỗi THẬT của bản Python → ghi vào mục 7 (Lỗi sửa khi chuyển), test viết theo hành vi ĐÚNG
   (đánh dấu `py_bug=<mã>` để bộ test bỏ qua ô đó khi chạy bản Python); còn lại = sai test, sửa test.
4. Chủ repo muốn **gài lỗi thử (mutation)** cho phần quan trọng (quyền, phiên, rollback, mã hoá): sửa sai 1 dòng Go → test phải ĐỎ,
   rồi trả lại. Ghi lại lỗi đã gài trong "Tiến độ".
5. Báo cáo tiếng Việt: đã test thật gì / chưa; ảnh Playwright 390×844 @2x khi đụng giao diện.

## 1. Mục tiêu và giới hạn
- 1 binary Go tĩnh (`CGO_ENABLED=0`) `amp` cho amd64 / arm64 / **armv7** (bắt buộc, Raspberry Pi cũ).
- Image: `alpine` (hoặc distroless) + binary `amp` + Docker CLI + plugin compose (vẫn cần `docker compose` — xem 3.4) + Trivy cài khi bấm như cũ.
- **Không đổi gì người dùng thấy**: cùng giao diện (Alpine.js + Tailwind + glass.css), cùng URL, cùng API, cùng file dữ liệu.
  Người dùng kéo image mới là chạy, không đăng nhập lại, không mất cài đặt / lịch sử / Token / 2FA / SSO / kênh thông báo.
- Không thêm tính năng trong lúc chuyển. **Code có vấn đề phát hiện được trong lúc chuyển thì SỬA LUÔN trong bản Go** (chủ repo chốt
  2026-12-18) — không chép lại lỗi cũ sang Go. Quy trình ở mục 7.

## 2. Hợp đồng tương thích (KHÔNG được phá)
| Thứ | Yêu cầu |
|---|---|
| Thư mục `<data>` (`APP_DATA_DIR`, mặc định `/app/data`) | Đọc / ghi đúng các file hiện có: `appmanager.db`, `compose-good/`, `app-backups/`, `config-backups/`, `docker-config/`, `trivy/`, `self-update-job.json`, `self-update-result.json`, `self-update-progress.json`, `self-update-db.bak`, … (liệt kê đủ ở bước 0.2) |
| SQLite | Cùng file, cùng bảng / cột (`users settings update_cache app_prefs update_history login_attempts audit_log resource_samples` + `vuln_scans`). Migration chỉ THÊM cột, giữ đọc được bằng bản Python (để quay về bản Python được) |
| Setting (bảng `settings`, giá trị JSON / chuỗi) | Cùng khoá, cùng định dạng (danh sách đầy đủ: `grep -ohE "(get_setting\|set_setting)\(['\"][a-z_]+" -r app`) |
| Mật khẩu | Băm Argon2 PHC (`$argon2id$v=19$m=…,t=…,p=…$…`) của argon2-cffi: Go xác minh được mã băm cũ, băm mới cùng tham số |
| Cookie phiên `amp_session` | Định dạng itsdangerous `URLSafeTimedSerializer(session_secret, salt="appmanager-pro-auth")` (payload `{"u","r","v"}`, HMAC-SHA1, khoá dẫn xuất django-concat). Cookie do bản Python cấp phải dùng được ở bản Go và ngược lại |
| Cookie `amp_oidc`, `amp_theme`; localStorage / sessionStorage của giao diện | Giữ nguyên |
| 2FA | TOTP (30 s, 6 số, chống dùng lại `totp_last_step`), mã dự phòng đã băm như cũ |
| API Token `amp_…` | Chỉ lưu SHA-256 trong setting `api_tokens`; quyền read / update / full + `_NEVER` / `_UPDATE_POST` y hệt |
| API HTTP / WebSocket | Cùng đường dẫn, phương thức, mã trạng thái, tên trường JSON, thông báo lỗi (`detail`). Đặc biệt các API Home OS dùng: `/api/apps` (`name, title, status, version, remote_version, has_update, can_update, is_self, auto_hold.code`), `/api/apps/{name}/start|stop|restart|update|check`, `/api/jobs/{id}` (`status`, `progress {stage, percent}`, `result.message` / `error`), `/api/health`, `/api/auth/homeos` |
| Máy chủ phụ | Máy chính Go ↔ máy phụ Python (≥ 0.17) và ngược lại phải chạy được |
| File `.ampbak` | Bản Go mở được file do Python tạo và ngược lại (scrypt N=2^15 r=8 p=1, AES-256-GCM, AAD = phần đầu, zlib) |
| Web Push | Khoá VAPID cũ (`webpush_vapid`) dùng tiếp → thiết bị không phải đăng ký lại |
| Nhãn / tên do AppManager tạo | `<tên>-amp-old`, nhãn RUN / compose, tag image dự phòng, … như cũ |
| Tự cập nhật | Bản Python tự cập nhật sang bản Go qua `self_update_helper` cũ phải thành công; bản Go lỗi → trả về bản Python (rollback) |

## 3. Kiến trúc Go đề xuất (chốt với chủ repo ở bước 0.1)
### 3.1 Thư mục
```
go/                         # module riêng như OmniDrive server/
  cmd/amp/                  # main: `amp` (web), `amp self-update-helper`, `amp healthcheck`, `amp reset-auth`
  internal/
    httpapi/                # router + middleware (Origin, quyền, audit) + handler chia theo nhóm (xem 3.3)
    auth/ users/ tokens/ oidc/ homeoslink/
    db/                     # SQLite + migration (modernc.org/sqlite — pure Go, chạy armv7, Home OS đã dùng)
    docker/                 # client Engine API qua /var/run/docker.sock (net/http thuần, KHÔNG kéo SDK docker/docker)
    registry/ updater/ compose/ runmgr/ backup/ snapshot/ selfupdate/
    notify/ (+ notify/channels/*.go mỗi kênh 1 file) webpush/
    scheduler/ jobs/ logs/ policy/ prune/ monitor/ vuln/ servers/ net/ cfgbackup/ i18n/ datasetup/
  web/                      # embed: templates (html/template), static (dùng chung file với app/ tới đợt 5)
```
### 3.2 Thư viện (ít phụ thuộc → ít lỗ hổng)
- Chuẩn Go: `net/http` (router 1.22+ pattern), `crypto/*` (AES-GCM, ECDH / ECDSA P-256, RSA, HMAC), `html/template`, `log/slog`.
- `golang.org/x/crypto` (argon2, scrypt), `golang.org/x/net/websocket` hoặc `github.com/coder/websocket` (chọn 1),
  `modernc.org/sqlite`, `go.yaml.in/yaml/v4` (Node API giữ chú thích / thứ tự khi sửa compose — thay ruamel round-trip; kiểm kỹ bằng test C-yaml-*),
  `github.com/robfig/cron/v3` (Backup Manager đã dùng) hoặc tự viết lịch (chỉ có interval + giờ cố định).
- Bỏ được: `aes.py`, `ec256.py`, RSA thuần Python trong `oidc.py` → dùng `crypto/*` chuẩn (vẫn giữ test véc-tơ RFC để chắc kết quả giống).
- `segno` (QR 2FA): dùng thư viện QR nhỏ (vd `rsc.io/qr`) hoặc sinh SVG như cũ.
### 3.3 Tách file quá dài (quy tắc: **file Go ≤ ~600 dòng**, mỗi bước ≤ 1 phiên)
| File Python (dòng) | Tách thành |
|---|---|
| `app/main.py` (2520, 131 route) | `httpapi/` theo nhóm: `pages.go` (/, /login, /docs, /sw.js, /manifest.json), `auth_*.go` (login / 2FA / password / setup / me), `apps.go` (danh sách, details, versions, prefs, start/stop/restart), `compose_*.go` (compose, to-yaml / to-ui, validate, lint, apply, apply-status, rollback, duplicates, convert, run-command), `update.go` (update, update-all, jobs, ws update), `setup_data.go`, `users.go`, `sso.go`, `homeos.go`, `config_backup.go`, `tokens.go`, `servers_*.go` (quản lý + proxy), `notify.go`, `system.go` (storage, prune, caches, api-status, registry-logins, history, settings), `vulns.go`, `logs.go` (+ ws logs), `backups.go`, `ws.go` (task-manager, deploy), `openapi.go` |
| `registry_checker.py` (1448) | `registry/client.go` (token, HEAD/GET manifest, 429), `digest.go` (so digest, đa kiến trúc), `tags.go` (liệt kê / lọc tag, semver), `channels.go` (kênh / biến thể `latest` ↔ `latest-full`, beta/dev), `changelog.go` (GitHub release, lọc checksum), `cache.go` |
| `compose_manager.py` (1319) | `compose/file.go` (đọc / sửa YAML), `deploy.go`, `apply.go` (lưu + kiểm tra 10 s), `watch.go` (theo dõi nền 120 s, `_APPLY_STATE`), `uninstall.go`, `validate.go` (`docker compose config` + `locate_compose_error`) |
| `updater.go` ← `updater.py` (1075) | `updater/update.go` (pull → recreate), `health.go` (`_wait_healthy`, `_judge`, `hc_limit`), `rollback.go`, `locks.go` (`_UPDATE_LOCKS`), `progress.go` (`HEALTH_PROGRESS`, log stage cho `jobs._progress` và `updProg()` của app.js — CHỮ LOG PHẢI GIỮ NGUYÊN) |
| `run_manager.py` (813) | `runmgr/inspect.go` (inspect → cấu hình), `recreate.go`, `yaml.go` (`body_from_yaml`), `command.go` (lệnh docker run tương đương), `recover.go` |
| `notify.py` (716) | `notify/notify.go` (sự kiện, giờ im lặng, deferred, private, native style), `text.go` (`T` đa ngôn ngữ), `channels/<kênh>.go` × 17 |
| `database.py` (716) | `db/db.go`, `migrate.go`, `settings.go`, `history.go`, `audit.go`, `cache.go`, `samples.go` |
| `app_backup.py` (714) | `backup/scan.go` (chọn file cài đặt, loại thư mục media…), `archive.go`, `restore.go` |
| `self_update_helper.py` (523) | `selfupdate/helper.go` (lệnh `amp self-update-helper`), `job.go` (định dạng job / result / progress JSON giữ nguyên) |
| Giao diện `index.html` (5309) / `app.js` (3795) | KHÔNG bắt buộc tách trong đợt chuyển. Nếu tách: `index.html` → partial `{{template}}` theo cửa sổ (cập nhật, log, compose, cài đặt từng mục); `app.js` → 3–4 file như OmniDrive (danh sách + cửa sổ / cài đặt / compose + log) qua `window.AMP`. Làm ở đợt riêng sau khi Go xong, có e2e bảo vệ |
### 3.4 Phần vẫn gọi lệnh ngoài
- `docker compose` (up / down / config / pull) — giữ CLI như bản Python (tự viết lại compose là quá rủi ro). `docker pull` khi tải lại theo digest có thể thay bằng Engine API.
- Trivy như cũ.
### 3.5 Template
Jinja dùng rất ít (`if/for/include/macro/set`, ~90 chỗ). **Đã chốt ở bước 1.1 (khác đề xuất cũ `html/template`):** gói
`go/internal/jinja` đọc thẳng các file Jinja hiện có (dùng CHUNG với bản Python tới đợt 5, không phải sửa / nhân đôi template)
và cho ra kết quả **giống Jinja2 từng byte** (autoescape như Starlette, `-` bỏ khoảng trắng, macro / include / from-import,
`tojson` = `htmlsafe_json_dumps` sort_keys). `html/template` sẽ phải viết lại template và tự xoá chú thích HTML → khó so.
Cú pháp chưa hỗ trợ → lỗi lúc khởi động (nạp sẵn template). Test: `go test ./internal/jinja` (với `AMP_PY`) so với Jinja2 thật.
### 3.6 Đã chốt ở bước 1.1 (chủ repo xem lại được)
- Go **1.27.5** (bản ổn định mới nhất, 2026-12-08; 1.28 mới là rc nên chưa dùng). `go` tự tải toolchain theo `go/go.mod`. yaml là `go.yaml.in/yaml/v4` **v4.0.0** — tag ổn định mới nhất, không có bản mới hơn.
- File giao diện đọc lúc chạy từ `AMP_WEB_DIR` (mặc định tự dò `./app`, `../app`, `/app/app`) — dùng chung `app/templates`,
  `app/static`, `assets/` với bản Python. Nhúng (`go:embed`) để ở đợt 5 khi bỏ Python.
- Số phiên bản: `-ldflags -X …/internal/config.Version=…`; không có thì đọc `APP_VERSION` trong `app/core/docker_client.py`
  (bot vẫn quản lý một chỗ). `BUILD_ID` tính GIỐNG bản Python → cùng file thì cùng mã (`?v=`, tự tải lại trang cũ).
- `time/tzdata` nhúng vào binary (TZ chạy cả trên image không có tzdata).
- Lệnh: `amp` (= `amp serve`, `-listen` / `AMP_LISTEN`, mặc định `:8000`), `amp healthcheck [-url]`, `amp version`.
- Nhánh: phiên Claude Code bị giới hạn push vào nhánh `claude/…` của phiên → code Go nằm ở nhánh đó (chưa vào `main`),
  chủ repo đổi tên / gộp vào nhánh `go` khi muốn. Lịch (3.1) chốt khi tới bước đó.
- (bước 2.4) WebSocket: `github.com/coder/websocket` (không phụ thuộc thêm, theo `net/http`, hỗ trợ mã đóng riêng 4401 / 4403).
  Kiểm Origin vẫn bằng `origin_allowed` của AppManager (thư viện không kiểm lại). Route WebSocket nằm ở mux riêng: GET thường /
  POST tới `/ws/…` trả 404 như Starlette.
- (bước 1.6) `/openapi.json` KHÔNG sinh từ bảng route Go: FastAPI tự dựng lược đồ (tên model, `summary`, lỗi 422…), viết lại
  bằng tay vừa dài vừa dễ lệch. Bản Go nhúng ảnh chụp `go/internal/httpapi/apidocs/openapi.json` + `guide.json` (`_API_GUIDE`)
  do `python scripts/gen_openapi.py` sinh (`--check` = chỉ kiểm tra), chỉ thay `info.version`. Đổi API trong `app/main.py`
  (hoặc FastAPI được nâng) → chạy lại script; `cross/x_docs.py` so từng byte nên ảnh chụp cũ sẽ bị báo. Đợt 5 (bỏ Python):
  ảnh chụp thành nguồn chính, thêm / đổi API thì sửa tay file JSON (hoặc sinh từ bảng route Go nếu khi đó đáng làm).

## 4. Các đợt và bước (mỗi bước ≈ 1 phiên; `[ ]` → `[x]` khi xong)
### Đợt 0 — Chuẩn bị (không viết code app)
- [ ] 0.1 Chốt với chủ repo: thư viện WebSocket / cron, alpine hay distroless, tên nhánh `go`, image `:go`.
- [ ] 0.2 Đo bản Python hiện tại: cỡ image 3 kiến trúc, RAM lúc rảnh / lúc cập nhật, thời gian khởi động, Trivy (số lỗi theo mức). Liệt kê ĐỦ file trong `<data>`, mọi khoá setting, mọi cột DB (`docs/go/INVENTORY.md`).
- [~] 0.3 **Bộ test hộp đen** `tests/parity/` (Python + httpx, chạy qua HTTP với `AMP_URL`, không import `app.core`): khung chạy, tạo dữ liệu mẫu, so 2 máy chủ (Python ↔ Go) cùng dữ liệu. Chạy toàn bộ trên bản Python → PASS. Chi tiết `docs/go/TESTS.md` mục 1.
  (Đã có: khung `lib.py`, `run.sh`, nhóm H `t_h_pages.py`, chéo `cross/x_db.py`. Còn: dữ liệu mẫu `fixtures/`, A, R, đồng hồ giả.)
- [ ] 0.4 Ghi lại "ảnh chụp" câu trả lời API của bản Python (golden JSON, đã bỏ trường thay đổi theo thời gian) cho mọi route GET trong 3 trạng thái dữ liệu mẫu.
### Đợt 1 — Nền (chưa đụng Docker)
- [x] 1.1 Module `go/`, `amp` chạy, cấu hình env (`APP_DATA_DIR`, `TRUSTED_PROXIES`, `EMBED_ORIGINS`, `RESET_AUTH`, `TZ`, …), log, phục vụ static + template (`/`, `/login`, `/sw.js`, `/manifest.json?icon=`, `BUILD_ID`, `Cache-Control`).
- [x] 1.2 DB: mở file cũ, migration, settings, audit, lịch sử (đọc).
- [x] 1.3 Đăng nhập: Argon2, cookie itsdangerous, khoá IP bền vững, `TRUSTED_PROXIES`, Origin, setup Quản trị đầu tiên (BEGIN IMMEDIATE), `RESET_AUTH`.
- [x] 1.4 2FA + mã dự phòng, đổi mật khẩu, `revoke_sessions`, `/api/auth/me|security`.
- [x] 1.5 Vai trò (`role_allows` y hệt), tài khoản `/api/users*`, audit + lọc theo người.
- [x] 1.6 API Token, `/api/health`, `/docs`, `/openapi.json` (lược đồ = ảnh chụp sinh từ bản Python — mục 3.6; so từng byte với bản Python).
### Đợt 2 — Đọc Docker + registry
- [x] 2.1 Client Docker (socket): list / inspect / images; `manage_kind()`; danh sách app `/api/apps`, start / stop / restart / kill, `/api/backups` (details → 2.2 vì cần kiểm tra bản mới; logs / stats → 2.4).
- [x] 2.2 Registry: token, HEAD digest (quota Docker Hub), GHCR / private / `DOCKER_CONFIG`, `net.client()` (cache SQLite, tạm dừng khi 429).
- [x] 2.3 Tag / kênh / biến thể / semver, `/versions`, `/channel-preview`, `/image-tags`, changelog GitHub, lọc checksum.
- [x] 2.4 Log: khoảng / tìm / mức / ANSI / tải luồng; WebSocket `/ws/logs/{id}`, `/ws/task-manager`; tài nguyên + `resource_samples`; storage.
### Đợt 3 — Tính năng phụ
- [x] 3.1 Lịch (mọi job trong `scheduler.py`) + `update_policy` (`hold_reason`, `due_today`).
- [x] 3.2 Thông báo lõi + 8 kênh đầu (ntfy, Gotify, Webhook + HMAC + AES-GCM, Telegram, Discord, Slack, Teams, Google Chat) — làm luôn
  mọi kênh HTTP (Mattermost, Matrix, Signal, Bark AES-CBC, Pushover, Pushbullet, Apprise).
- [x] 3.3 Kênh còn lại: Email SMTP + Web Push (VAPID / RFC 8291, `/api/notify/webpush*`) — các kênh HTTP khác đã xong ở 3.2.
- [x] 3.4 SSO / OIDC (PKCE, JWKS, RS/ES, nhóm → vai trò) + liên kết Home OS (vé HMAC).
- [x] 3.5 Sao lưu cấu hình `.ampbak` + khôi phục (đọc chéo file Python ↔ Go).
- [x] 3.6 Nhiều máy chủ (proxy, `RemoteError`, 424, `watch_once`), jobs (kho việc + `GET /api/jobs*`; route bắt đầu cập nhật ở 4.4).
- [x] 3.7 Quét lỗ hổng (cài Trivy, quét, chấp nhận, lịch), bộ nhớ đệm `/api/system/caches*`, i18n máy chủ.
- [x] 3.8 Thiết lập thư mục Data (`data_setup`), prune / dọn SSD, compose lint (`/api/compose/lint`, `SERVICE_KEYS`, gợi ý).
### Đợt 4 — Ghi (rủi ro cao; mỗi bước phải qua bộ Docker thật liên quan + gài lỗi thử)
- [x] 4.1 Sao lưu / khôi phục cài đặt app (`app_backup`) + compose chạy tốt (`compose_snapshot`).
- [x] 4.2 Cập nhật app compose / CasaOS: pull → recreate → health (`hc_limit`) → rollback 2 tầng; khoá mỗi app; log + `progress`.
- [x] 4.3 Cập nhật app docker run (`run_manager`): tạo lại từ inspect, `<tên>-amp-old`, mạng / IP tĩnh / alias / sidecar / `--link`, `--rm`, phục hồi sau sự cố.
- [x] 4.4 Update-all, auto-update, jobs HTTP, WebSocket `/ws/update*`, thông báo kết quả.
- [x] 4.5 Sửa / lưu compose (apply + theo dõi nền + tự trả compose cũ + trình sửa trực quan), deploy (`/ws/deploy`), gỡ app, docker run → compose.
- [x] 4.6 Tự cập nhật AppManager (`amp self-update-helper`): compose + docker run, mất điện giữa chừng, rollback; **Python → Go** và **Go → Python** (hai chiều đó chưa chạy được ở máy build — xem mục 8).
### Đợt 5 — Thay bản Python
- [x] 5.1 Image Go (alpine + docker CLI + compose), healthcheck, `release.yml` / `auto_update.py` / `tests.yml` chuyển sang Go (`go vet`, `go test`, govulncheck, build armv7). Workflow `release-go.yml` đẩy tag `beta` và `go` (không đụng `:latest`).
- [~] 5.2 Chạy TOÀN BỘ `docs/go/TESTS.md` + 43 bộ `tests/docker/` (bản Go) + so cỡ image / RAM / Trivy với số đo 0.2. CI beta: job `Go black-box` chạy các bộ HTTP `tests/parity/t_*.py` với binary Go; job Docker scenarios khởi động binary Go (`AMP_IMPL=go`) cho mọi máy chủ HTTP. Bộ gọi thẳng `app.core` (docker run / compose trong tiến trình) vẫn là Python — chưa đổi được sang Go nếu không viết lại. Số đo image đã có (Python 97 MB, Go ~35 MB). RAM / Trivy trên CasaOS thật chưa đo ở máy build.
- [~] 5.3 Beta: image `:beta` / `:go` (0.35.14-beta.4, cao hơn `:latest`) để bản đang chạy `:latest` thấy kênh và tự cập nhật. Phần chủ repo cài trên CasaOS thật và dùng ≥ 1 tuần chưa tính là xong.
- [ ] 5.4 Merge vào `main`, xoá `app/**/*.py`, `requirements.txt`; sửa `CLAUDE.md`, README, CONTRIBUTING. Phát hành bản 1.0.0 hoặc 0.40.0 (chủ repo chọn).

## 5. Rủi ro đã biết
- ruamel giữ định dạng YAML tốt hơn yaml.v3 (dấu ngoặc kép, dòng trống, chú thích cuối dòng). Nếu không giữ được 100 % → chỉ ghi đúng phần sửa (vá theo dòng) thay vì dump lại cả file. Test C-yaml-*.
- `docker` SDK Python tự xử lý nhiều chi tiết (`HostConfig`, networking lúc create). Tạo lại container docker run phải so `docker inspect` trước / sau từng trường (test R-*).
- Hành vi thời gian (lịch, giờ im lặng, `first_seen`, TZ) → test có đồng hồ giả (`AMP_FAKE_NOW` chỉ khi `AMP_TEST=1`).
- Chữ log của updater được giao diện (`updProg()`) và `jobs._progress` đọc → giữ nguyên từng chữ.

## 6. Đo lường cần đạt (so với số đo 0.2)
Image nhỏ hơn ≥ 50 %, RAM rảnh nhỏ hơn ≥ 50 %, khởi động < 1 s (chưa tính Docker), Trivy: 0 lỗi HIGH/CRITICAL từ phần của AppManager, govulncheck sạch.

## 7. Lỗi sửa khi chuyển (chủ repo chốt 2026-12-18)
Trong lúc đọc / chuyển code, gặp chỗ có vấn đề (lỗi logic, race, lỗ hổng bảo mật, rò tài nguyên, xử lý lỗi thiếu, giới hạn sai,
thông báo lỗi khó hiểu, code chết, trùng lặp, hiệu năng kém…) → **sửa luôn ở bản Go**, không giữ "giống bản Python" cho chỗ đó.
1. Ghi 1 dòng vào bảng dưới: mã `FIX-nn`, file Python + dòng, vấn đề, cách sửa trong Go, ảnh hưởng tới người dùng / Home OS.
2. Viết test theo hành vi ĐÚNG (bản Go phải qua). Test đó chạy trên bản Python thì đánh dấu `py_bug=FIX-nn` (bỏ qua / mong đợi đỏ),
   và thêm vào `tests/parity/ALLOWED_DIFF.md` để test so sánh Python ↔ Go không báo sai khác.
3. **Không được phá hợp đồng tương thích (mục 2)** khi sửa: đổi tên trường / mã trạng thái / định dạng file mà Home OS, máy phụ
   bản cũ hoặc dữ liệu cũ đang dùng → chỉ làm khi có cách tương thích (vd thêm trường mới, giữ trường cũ) và hỏi chủ repo trước.
4. Lỗi **bảo mật nghiêm trọng** đang ảnh hưởng người dùng bản hiện tại → báo chủ repo ngay, sửa cả bản Python trên `main`
   (phát hành bản vá), không chờ bản Go.
5. Lỗi lớn cần đổi thiết kế (không phải sửa vài dòng) → ghi lại, hỏi chủ repo, làm sau khi chuyển xong nếu không gấp.
6. Báo cáo mỗi phiên: liệt kê `FIX-nn` mới; khi phát hành bản Go, gom các FIX người dùng thấy được vào `RELEASE_NOTES_NEXT.md` (tiếng Anh).

| Mã | Python (file:dòng) | Vấn đề | Sửa trong Go | Ảnh hưởng |
|---|---|---|---|---|
| FIX-01 | `app/main.py:145` (StaticFiles) | File tĩnh không có `Cache-Control` → trình duyệt tự đoán thời gian lưu đệm (iPhone có lúc giữ file cũ / tải lại thừa) | `?v=<mã build hiện tại>` → `public, max-age=31536000, immutable`; không `?v` / `?v` cũ → `no-cache` (ETag → 304) | Mở app nhanh hơn, không bao giờ dùng JS/CSS cũ. Home OS không ảnh hưởng |
| FIX-03 | `app/main.py:419` (`api_login`) | Tên không tồn tại → trả lời ngay (không băm Argon2) → đo thời gian là biết tên đăng nhập có thật (đo: 18 ms so với 68 ms) | Luôn băm (băm giả khi không có tài khoản) | Không thấy khác, chỉ chặn dò tên |
| FIX-04 | `app/core/auth.py:365` (`setup_first_admin`) | Quản trị đầu tiên nhận MỌI tên ≥ 3 ký tự (khoảng trắng, `<`, `token:…` — trùng cách ghi người dùng của API Token trong nhật ký) trong khi tài khoản khác phải theo `USERNAME_RE` | Dùng cùng `validate_username` (câu lỗi như khi thêm tài khoản) | Máy mới cài: tên lạ bị từ chối với câu hướng dẫn. Tài khoản cũ không ảnh hưởng |
| FIX-05 | `app/core/database.py:178` (`RESET_AUTH`) | Quên xoá `RESET_AUTH=true` → MỖI lần khởi động lại / cập nhật xoá hết tài khoản (kể cả Quản trị vừa tạo lại) | Chỉ xoá 1 lần cho mỗi lần bật: setting `reset_auth_applied`; khởi động không có biến thì bỏ dấu; log cảnh báo nhắc xoá biến | Không mất tài khoản bất ngờ. Bản Python bỏ qua khoá mới này |
| FIX-06 | `app/core/auth.py` (`ph.hash/verify`) | Mỗi lần băm Argon2 dùng 64 MB RAM, không giới hạn số lần cùng lúc → nhiều yêu cầu đăng nhập song song có thể làm máy nhỏ hết RAM | Tối đa 2 lần băm cùng lúc, còn lại xếp hàng | Không thấy khác |
| FIX-07 | `main.py` `/api/auth/2fa/setup` | Tài khoản do SSO tạo vẫn bật được 2FA qua API (giao diện ẩn), nhưng đăng nhập SSO không bao giờ hỏi mã và không tắt được (cần mật khẩu không ai biết) | 400 "This account signs in with SSO — …" | Không thấy khác (giao diện đã ẩn mục này với tài khoản SSO) |
| FIX-08 | `main.py` `/api/auth/password`, `/2fa/disable`, `/2fa/backup-codes` | Sai mật khẩu / mã 2FA ở đây không tính vào khoá IP → ai có cookie phiên (vd máy bị mượn) dò mật khẩu không giới hạn | Tính như đăng nhập sai (5 lần → khoá IP 15 phút, 429, có báo "IP bị khoá"); IP đang khoá → 429 | Gõ sai mật khẩu cũ 5 lần liền ở Cài đặt → bị khoá 15 phút như đăng nhập |
| FIX-09 | `database.create_user` | Tài khoản mới có `session_ver` = 1 → xoá "bob" rồi tạo lại "bob" (có thể là người khác) thì cookie phiên cũ của "bob" lại dùng được, với vai trò mới | `session_ver` khởi đầu = giờ Unix micro giây (cookie cũ không thể trùng; bản Python vẫn đọc được) | Không thấy khác |
| FIX-10 | `update_policy.parse` | `app_prefs.policy` là JSON nhưng không phải object (vd `[]`) → `normalize` lỗi AttributeError → `/api/apps` trả 500 cho MỌI app | không phải object → quy tắc mặc định | Không thấy khác (giá trị hợp lệ) |
| FIX-11 | `/api/health` | gọi `list_all_apps(False)` (không đọc bộ đệm) → `updates` luôn `[]`, `apps.updates` luôn 0, `last_checked` luôn "" dù tài liệu nói "apps that have an update" | đọc bộ đệm: trả đúng app có bản mới | Uptime Kuma / Home Assistant thấy app có bản mới |
| FIX-12 | `app/main.py` `/ws/logs/{id}` (docker-py `_stream_raw_result(chunk_size=1)`) | Container chạy với TTY (`-t`, `tty: true`): log trực tiếp đọc TỪNG BYTE, mỗi byte gửi 1 tin WebSocket và giải mã riêng → chữ có dấu / ký tự ngoài ASCII thành `��`, rất nhiều tin nhỏ | Đọc theo khối 16 KB, không cắt giữa ký tự UTF-8 | Log trực tiếp của app chạy TTY hiện đúng tiếng Việt / emoji; nhẹ hơn |
| FIX-13 | `scheduler.run_auto_update_job` | `app_prefs.policy` hỏng (không phải JSON object) → `ValueError` dừng CẢ vòng tự cập nhật mỗi 5 phút, mọi app khác không được cập nhật | App đó dùng quy tắc mặc định, các app khác vẫn chạy | Một quy tắc hỏng không chặn tự cập nhật của cả máy |
| FIX-14 | `app/main.py` `GET /api/history/{id}/log` | id rất lớn (> 2^63) → 500 (`OverflowError` của sqlite3) | 404 "Not found" | Không lộ lỗi 500 |
| FIX-15 | `app/core/oidc.py` (`discover`, `_check_signature`, `_check_claims`, `finish`) | dữ liệu nhà cung cấp sai kiểu → 500 (AttributeError / ValueError / TypeError): header / payload id_token không phải object, `keys` của JWKS không phải danh sách hoặc có phần tử không phải object, `issuer` / `iss` không phải chuỗi, `exp` / `iat` không đổi được ra số, nonce / state có ký tự ngoài ASCII (`compare_digest`), phản hồi token không phải object, `id_token` không phải chuỗi | Câu lỗi SSO dễ hiểu tương ứng (redirect `/login?sso_error=…`, có nhật ký); khoá JWKS hỏng thì bỏ qua, thử khoá kế tiếp | Nhà cung cấp cấu hình sai không làm trang lỗi 500 |
| FIX-16 | `app/core/config_backup.py` (`decrypt`, `summary`, `restore`) | file `.ampbak` sửa tay sai kiểu → 500: `version` không phải số, `kdf` không phải object, thiếu `n` / `r` / `p`, `r` / `p` âm, nonce > 12 byte, phần tử trong tóm tắt không phải object | 400 với câu lỗi tương ứng ("This is not an AppManager configuration backup", "Unsupported encryption…", "Wrong password, or the file was damaged / changed"); tóm tắt coi phần tử hỏng là object rỗng | File hỏng không làm trang lỗi 500 |
| FIX-17 | `app/core/servers.py` (`_load`, `probe`, `trim_app`) + `app/main.py` (`/api/servers/{id}/apps`, `/backups`, `/backups/restore`) | máy phụ trả JSON sai kiểu (không phải object, phần tử app / sao lưu không phải object, `icon` không phải chuỗi) hoặc setting `remote_servers` có phần tử hỏng (sửa tay / khôi phục `.ampbak` sửa tay) → 500 (AttributeError / KeyError), cả trang Máy chủ lỗi; `watch_once` dừng | 502 "… did not answer like AppManager …"; phần tử hỏng bỏ qua; `icon` không phải chuỗi giữ nguyên | Máy phụ / dữ liệu lạ không làm trang lỗi 500 |
| FIX-18 | `app/core/vulnscan.py` (`trivy_info`) | setting `vuln_trivy` là JSON hợp lệ nhưng không phải object (sửa tay / khôi phục `.ampbak` sửa tay) → `info["installed"] = …` lỗi → `GET /api/vulns` 500, cả mục Quét lỗ hổng không mở được | coi như rỗng (`{installed, arch}`) | Setting hỏng không làm trang lỗi 500 |
| FIX-19 | `app/core/app_backup.py` (`list_backups`, `restore_backup`, `_restore_selected`) | file `.json` mô tả bản sao lưu sửa tay sai kiểu (không phải object, `source` / `roots` / `file_max_bytes` sai kiểu) → 500 (AttributeError / TypeError) ở cả `GET /api/backups` (mọi bản sao lưu không xem được) lẫn khôi phục | danh sách: coi như không có mô tả (version / source rỗng); khôi phục: không phải object → 400 "Backup metadata is missing"; trường sai kiểu → coi như rỗng / mặc định | File mô tả hỏng không làm trang lỗi 500 |
| FIX-20 | `app/core/app_backup.py` (`_safe_members`) | hardlink trong file nén trỏ ra NGOÀI thư mục app bằng đường dẫn tương đối (`../../x`) không bị chặn (chỉ chặn `/…`) → khôi phục tạo hardlink tới file ngoài AppData | 400 "Restore failed: Unsafe link in backup: …", không ghi gì | Chỉ bản sao lưu bị sửa có hardlink như vậy mới khác |
| FIX-21 | `app/core/updater.py` (`update_app_stream`, nhánh `except`) | cập nhật bị sập: `tee_log` đã thêm dòng `[ERROR] Unexpected error: …` vào nhật ký, rồi `chunks.append` thêm đúng dòng đó lần nữa → Lịch sử hiện dòng lỗi hai lần | chỉ ghi một lần | Nhật ký Lịch sử khi cập nhật sập không bị đúp dòng |
| FIX-22 | `app/core/updater.py:123` (`_healthcheck_limit`) | `Retries or 3` coi `Retries: 0` là thiếu → chờ như 3 lần (healthcheck "hỏng ngay lần đầu" bị chờ thêm) | `0` giữ nguyên `0`; thiếu khoá vẫn là mặc định Docker = 3. `Interval` 0 / thiếu vẫn 30s | App có healthcheck `retries: 0` kết luận nhanh hơn, đúng cấu hình |
| FIX-23 | `app/core/updater.py:267` (`_rollback_to_previous`) | gắn lại tag image cũ lỗi nhưng còn bản sao lưu dữ liệu thì vẫn `compose up`. Tag (thường `latest`) vẫn trỏ vào image mới → lần "quay lui" chạy lại đúng bản hỏng | chỉ `compose up` khi file compose đã trả về một tag khác. Không có tag cũ thì dừng, báo `Cannot restore previous image` | Rollback không chạy lại image mới khi không gắn lại được tag |
| FIX-24 | `app/core/updater.py:832` | `docker compose up -d --remove-orphans` kể cả khi chỉ cập nhật một service → Docker xoá mọi container không khai báo trong file (kể cả service khác cùng project) | `--remove-orphans` chỉ khi cập nhật cả file (không có tên service). Rollback vẫn `--force-recreate --no-deps` | Cập nhật một service không xoá container bên cạnh |
| FIX-25 | `app/core/updater.py:732` (`_bump_compose_image_tag`) | không sửa được compose (image `${VAR}`, không thấy service) thì chỉ ghi log job, không có dòng Lịch sử → lỗi biến mất khi job hết | ghi Lịch sử `failed` với đúng câu lỗi | Lịch sử còn dòng lỗi, không cần mở lại log job |
| FIX-26 | `app/core/run_manager.py` (`_create_sync` + `recreate_stream`) | nối mạng phụ lỗi thì exception nổ trước khi gán `new_id` → rollback không xoá được container mới vừa tạo | vẫn trả id đã tạo để rollback xoá (force) | Không để lại container mồ côi khi nối mạng phụ hỏng |
| FIX-27 | `app/self_update_helper.py:458` (rollback, sau `split_ref`) | gắn lại tag image cũ lỗi nhưng helper vẫn `compose up`. File compose không đổi thì tag (thường `latest`) vẫn trỏ image mới → quay lui chạy lại đúng bản hỏng | không `up` khi nội dung file không đổi; log `[ERROR] Cannot re-tag previous image: …`, kết quả `Cannot restore previous image`. File đã trả về chữ khác thì vẫn `up` (cùng luật FIX-23) | Tự cập nhật chính AppManager không chạy lại bản hỏng khi không gắn lại được tag |
| FIX-28 | `app/self_update_helper.py:62` (`split_ref`) | image `repo@sha256:…` không gắn tag được (`split_ref` trả rỗng) nhưng helper vẫn `compose up` khi file không đổi | log `image is pinned by digest`, không `up` nếu compose không đổi; không bịa tag `latest`. File đã đổi thì vẫn `up`, không gọi tag | Rollback image ghim digest không kéo bản mới lên khi file compose không đổi |
| FIX-29 | `app/core/updater.py:488` (`_collect_self_update_result_locked`) | `claimed.unlink` trước `add_update_history`. Ghi Lịch sử lỗi thì mất file kết quả, lần sau không thử lại | lỗi ghi Lịch sử thì đổi tên file claimed về lại file kết quả. JSON hỏng vẫn xoá (như Python) | DB bận / mất điện lúc ghi Lịch sử không làm mất kết quả tự cập nhật |
| FIX-30 | `app/core/updater.py:347` (`_trigger_self_update_helper`) | luôn xoá helper rồi ghi đè job. Bấm lần hai trong 20 phút mất job cũ, không có dòng Lịch sử | helper còn sống → `A self-update is already running. Please wait for it to finish.` (không xoá helper). Helper đã chết trong 20 phút → Lịch sử `failed` `Self-update was replaced before the helper reported a result` rồi mới ghi job mới. Hết 20 phút vẫn để collect xử lý | Không mất dấu lần tự cập nhật trước khi bấm lại |
| FIX-31 | `app/core/updater.py:643` (`update_app_stream` `finally`) | `attach_update_log` luôn chạy. Collect ghi nhật ký dài của helper trước thì dòng ngắn "Helper launched" ghi đè | lần tự cập nhật thành công (`ok` và `self_update`) không gắn log ngoài. Lần thất bại vẫn gắn | Nhật ký Lịch sử của lần thành công là log helper, không bị rút còn một dòng |
| FIX-32 | `app/self_update_helper.py:169` (`edit_compose`) | `compose_original` chỉ nằm trong bộ nhớ. Sập sau khi đã ghi file compose thì không còn bản trước khi sửa | ghi `compose_original` vào file job trước khi sửa YAML | Mất điện giữa lúc sửa compose của chính AppManager vẫn trả được file cũ |
| FIX-33 | `app/self_update_helper.py:227` (`int(job.get("window") or 120)`, cùng kiểu ở dòng 337 và 415) | `window` = 0 bị coi là thiếu → chờ 120 giây | `0` giữ `0`; thiếu khoá hoặc số âm vẫn 120. Cửa sổ lúc bấm cập nhật vẫn kẹp 90–300 | Job ghi `window: 0` không bị chờ thêm 120 giây |
| FIX-34 | `app/self_update_helper.py:366` (và 429, 434, 467) | lệnh compose của helper không có `-p` / `--env-file`, trong khi `docker_client.compose_cmd` (`docker_client.py:255`) có khi đã biết project | job có `compose_project` (nhãn `com.docker.compose.project`) thì `docker compose -p <project>` và `--env-file <thư mục>/stack.env` nếu file đó tồn tại. Không có nhãn thì lệnh như cũ | Stack Portainer / project không phải tên thư mục không bị tạo lại sai project |
| FIX-35 | `compose_manager.py` `merge_ui_into_yaml` và `self_update_helper.py` `edit_compose` | mỗi lần bấm form hoặc helper sửa volume là dump lại cả file (mất chú thích, dòng trống, ngoặc, anchor, chuỗi `\|`) | file dạng khối chỉ vá đúng dòng / khối vừa đổi. Không đổi gì thì trả lại đúng byte. Service viết một dòng `{…}` mới dump | Sửa một cổng không viết lại phần còn lại của compose |
| FIX-36 | `parse_yaml_to_ui` + `merge_ui_into_yaml` | form điền `restart: unless-stopped`, `scheme: http`, `index: /`, `category: Utilities` khi file không có khoá đó, rồi ghi ngược vào file | chỉ ghi khi file đã có khoá, hoặc người dùng chọn khác giá trị mặc định | Mở form rồi lưu không thêm khoá mặc định |
| FIX-37 | `_parse_volume_entry` | cờ sau đường dẫn chỉ giữ `ro`; `:Z`, `:z`, `:cached`, `:ro,Z` mất khi lưu | giữ các token còn lại, `ro` vẫn là read-only | Mount SELinux / cache không bị tuột cờ |
| FIX-38 | `_parse_env_entries` + ghi lại danh sách env | dòng `DEBUG` (không có `=`, lấy từ máy chủ) thành `DEBUG=`. Giá trị `true`/`false` của khoá mật thành ô tick | `from_host` giữ `KEY` không có `=`. Khoá mật không thành checkbox | Biến lấy từ host và mật khẩu không bị đổi nghĩa |
| FIX-39 | `merge_ui_into_yaml` title CasaOS | title dạng map luôn ghi thêm `en_US`, bỏ quên `en_us` đang có | sửa đúng khoá ngôn ngữ đang có (`en_US`, không thì `en_us`, không thì khoá đầu) | Không nhân đôi title |
| FIX-40 | `app/main.py` `api_user_save` / `api_user_delete` / `api_oidc_callback` | đếm Quản trị rồi mới ghi: hai yêu cầu cùng lúc (Python: khi kèm đặt lại mật khẩu) đều qua, không còn Quản trị nào | điều kiện nằm trong câu UPDATE / DELETE (`_KEEPS_ADMIN` / `keepsAdmin`), sửa cả Python và Go | Người đến sau nhận 400 như trước |
| FIX-41 | `go/internal/db/users.go` `writeUser`, `httpapi` tài khoản / bảo mật / SSO | tài khoản bị xoá đúng lúc đang được sửa → 500 (do FIX-40); hai Quản trị cùng xoá một tài khoản đều nhận 200 và ghi nhật ký hai lần | `ErrNoUser` → 404 ở `writeHTTPError`, thu hồi phiên bỏ qua, SSO về trang đăng nhập | Python chạy đoạn ghi liền một mạch nên không có khe này |
| FIX-42 | `docker_client.list_all_apps`, `go/internal/apps` | nhãn `com.docker.compose.*` nằm sẵn trong image đủ để AppManager sửa / cập nhật / gỡ file compose của app khác | file phải khai báo đúng service VÀ image khớp, hoặc Compose thật sự tạo container (`config-hash` khác nhãn của image). Không khớp → `compose_issue: mismatch` (`compose_owner.py` / `provenance.go`), sửa cả Python và Go | App compose thật không đổi. File không phải của container → chỉ xem / chạy / dừng, gỡ thì chỉ xoá container |
| FIX-43 | `run_manager.recover_interrupted_sync`, `recreate_stream`, `compose_convert` | nhận container giữ tạm chỉ bằng tên `-amp-old` / `-pre-compose-<số>`: container của người dùng trùng tên bị đổi tên / xoá | dấu `<data>/run-pending/<app>.json` (tên tạm + ID đầy đủ) ghi trước khi đổi tên, hai bản dùng chung định dạng. Không có dấu → không đụng, cập nhật từ chối nếu trùng tên | Container `-amp-old` do bản cũ để lại (không có dấu) phải tự đổi tên / xoá |
| FIX-44 | `self_update_helper.recover_interrupted`, `go/internal/selfupdate` | bị cắt trước khi thay container, hoặc giữa lúc trả lại, vẫn báo `success` | job có `old_container_id`; so ID + image + nội dung compose → `failed` / `rolled_back` / `success` | Job do bản cũ ghi (thiếu ID): so bằng image |
| FIX-45 | `compose_manager.uninstall_app` | xoá cả thư mục AppData suy từ mount đầu tiên (có thể là thư mục chung), dù container khác đang dùng hay có ổ đĩa mount bên trong; xoá hỏng vẫn báo đã xoá | chỉ xoá thư mục của riêng app, có người dùng chung / có mount → giữ, báo đúng kết quả. `uninstall-check` thêm `appdata_delete` | Trước đây chọn xoá là xoá luôn dữ liệu app khác |
| FIX-46 | mọi chỗ ghi `docker-compose.yml` | ghi đè tại chỗ (mất điện → file dở), ghi xuyên symlink, không sao lưu được vẫn ghi, trả lại hỏng vẫn báo đã trả lại | `safe_write.py` / `pyx.WriteText`: file tạm + fsync + đổi tên, từ chối symlink; sao lưu lỗi thì không đổi gì | File compose là symlink phải thay bằng file thật |
| FIX-47 | mọi chỗ đọc YAML | alias trỏ vào chính khối chứa nó: Go tắt cả tiến trình (stack overflow), Python 500; alias lồng nhau ăn hết RAM | `yamlx` / `yaml_safe.py`: báo lỗi YAML có dòng, tối đa 200.000 node | Không file compose thật nào chạm giới hạn |
| FIX-48 | `go/internal/sched` | đổi lịch khi việc đang chạy → chạy song song lần hai (chỉ bản Go; APScheduler đã đúng) | cờ đang chạy theo mã việc | — |
| FIX-49 | `notify._run_worker`, `go/internal/notify` | một hàng đợi chung: kênh chết giữ tin của mọi kênh | mỗi kênh một hàng đợi (≤ 200 tin), tin nghiêm trọng đi trước | Thứ tự giữa các kênh không còn cố định |
| FIX-50 | `logs.fetch` / `download`, `/ws/logs` | giữ cả log trong RAM (50.000 dòng dài tuỳ ý; khung log khai tới 4 GB) | giữ 16 MB mới nhất, trả ≤ 4 MB, đọc từng đoạn 64 KB, dòng > 1 MB bị ngắt khi tải về | `capped` / `truncated` = true khi bị cắt |
| FIX-51 | `docker_client.compose_cmd`, `apps.ComposeCmd`, tự cập nhật | app chạy bằng `-f a.yml -f b.yml` chỉ được chạy lại với file đầu: mất cấu hình file sau; nhãn "file của app khác,file lạ" được nhận file đầu | mọi lệnh có đủ các file theo thứ tự + project + thư mục project; file để sửa = file sau cùng ghi `image`; thiếu một file → không đụng, nêu tên file; nhiều file chỉ nhận khi chính Compose tạo container. API thêm `compose_files` | Hai bản như nhau |
| FIX-52 | `run_pending.clear_stale`, `recover_interrupted_sync`, `runmgr` | container cũ cố ý giữ (tắt tự trả lại) bị xoá ở lần khởi động / cập nhật sau | không bao giờ xoá: đổi tên `<app>-kept-<id>`. Go: hỏi Docker lỗi không còn bị coi là "không có" | — |
| FIX-53 | `_wait_healthy`, `finish_old`, phục hồi | healthcheck còn `starting` (quá 120 s, hoặc lúc phục hồi) đã xoá container cũ → hỏng sau đó không trả lại được | cập nhật chờ tới 600 s; chưa kết luận → giữ container cũ + dấu, xem lại mỗi phút; compose theo dõi nền tới khi healthcheck kịp báo | Lưu / sửa cấu hình vẫn trả lời trong 120 s |
| FIX-54 | `self_update_helper.clear_stale`, `selfupdate` | xoá container đang dừng trùng tên `-amp-old` + cùng image dù không có dấu | `<data>/self-update-leftover.json` (tên + ID) ghi trước khi đổi tên; không đúng ID → không đụng | Container sót của bản cũ (chưa có dấu) phải tự xoá tay |
| FIX-55 | `safe_write`, `pyx.WriteText`, `compose/appdata.go` | chỉ kiểm tra chính file: thư mục cha là symlink vẫn ghi sang app khác | từ chối khi thư mục trong AppData / CasaOS là symlink vào app khác hoặc nằm sâu bên trong; thư mục app chuyển sang ổ khác vẫn được | — |
| FIX-56 | `compose/apply.go` (chỉ Go) | mỗi request một `Applier` riêng: `apply-status` luôn trống, lần lưu mới không huỷ theo dõi cũ | `ApplyState` dùng chung | — |
| FIX-57 | sửa cấu hình app docker run (chỉ Go) | không tải image, không kiểm tra container mới, xoá container cũ ngay | `runRequest`: tải image + kiểm tra + chẩn đoán như bản Python | — |
| FIX-58 | `yaml_safe`, `yamlx`, `logs` | YAML lồng quá sâu: Python báo lỗi không có dòng; đặt lại tên anchor bị báo nhầm là vòng; một dòng log > 4 MB trả nguyên / rỗng | tối đa 100 mức, lỗi có dòng; alias theo lần đặt gần nhất; giữ phần cuối của dòng, `truncated` = true | — |
| FIX-59 | `finish_old`, `runmgr.FinishOld`, `RecreateFromSnapshot` | Docker lỗi thoáng qua, bản mới bị gỡ / đổi tên, hoặc sửa app đang dừng → container cũ vẫn bị xoá | chỉ xoá khi `unproven()` rỗng; còn lại giữ container cũ + dấu, xem lại mỗi phút | — |
| FIX-60 | `compose_cmd`, `apps.ComposeCmd`, `updater`, `compose` (lưu / gỡ) | file override mất giữa pull / up / rollback → lệnh rơi về một file | trả lỗi `ComposeFilesError`; lệnh dựng một lần cho cả lượt, `CheckComposeFiles` ngay trước `up` | — |
| FIX-61 | khôi phục phiên bản từ bản sao lưu | đường dẫn trong bản sao lưu không thuộc bộ file hiện tại → chạy một file; Go: Docker lỗi cũng rơi về một file | dùng bộ file hiện tại, hoặc từ chối và nêu tên file | — |
| FIX-62 | `safe_write`, `pyx.WriteText` | symlink nằm NGOÀI AppData / CasaOS dẫn vào thư mục của app khác vẫn ghi | đường dẫn thật thuộc app nào thì đường dẫn ghi phải thuộc đúng app đó | Bí danh của cả AppData (`/mnt/data` → `/DATA`) bị từ chối |
| FIX-63 | `compose/lint_yaml.go`, `yamlx` (chỉ Go) | dòng rất dài / lồng 40.000 mức: dò vị trí lỗi 1–2 phút | dò từng cột tới 300, xa hơn dò nhị phân, tối đa 16 MB đọc lại; vượt giới hạn thư viện → "too many nested levels" có dòng / cột | Hết hạn mức thì cột = 1 |

**Tồn dư đã chấp nhận (đợt 2, hai bản như nhau):** app nhiều file mà file thứ hai hỏng vẫn hiện "có bản mới", bấm vào thì dừng an toàn; healthcheck `starting` mãi → container cũ được giữ và xem lại mỗi phút, không tự kết thúc; app compose có healthcheck quá 600 s tính là thành công, không tự trả lại sau đó và image cũ có thể bị dọn; bản sao lưu app nhiều file chỉ chứa nội dung file được chọn; symlink giữa hai thư mục đều nằm ngoài AppData / CasaOS chỉ được chặn ở thư mục cuối. Chưa thử: bản Go trên Docker thật, CasaOS thật, mất điện thật, `t_recover.py`.
| FIX-02 | `app/main.py` (mọi `@app.get`) | `HEAD` trên route GET trả 405 (FastAPI không tự thêm HEAD) → công cụ giám sát dùng HEAD (Uptime Kuma…) báo lỗi | `HEAD` = GET không có thân | Chỉ thêm cách gọi mới, không đổi gì đang chạy |

## 8. Tiến độ
- 2026-12-18: viết kế hoạch + kịch bản test (phiên này). Chưa có code Go.
- 2026-12-18: chủ repo chốt: lỗi phát hiện khi chuyển thì sửa luôn trong bản Go (mục 7).
- 2026-12-18 (phiên 2): **bước 1.1 + 1.2 xong**. `go/` (module, `cmd/amp`, `internal/{config,jinja,jsonx,i18n,db,auth,httpapi}`):
  phục vụ `/`, `/login`, `/sw.js`, `/manifest.json?icon=`, `/static/*`, `/assets/*`, header bảo mật + CSP / `EMBED_ORIGINS`,
  kiểm tra Origin cho POST/PUT/PATCH/DELETE `/api/*`, 404 / 405 JSON như FastAPI; DB: mở file cũ, migration (kể cả DB 0.16),
  settings, `RESET_AUTH`, audit, lịch sử (ghi / đọc / log), khoá IP (bảng `login_attempts`), `get_public_settings`.
  Đã test thật: `/login` Go **giống bản Python từng byte**; `index.html` + `auth.html` dựng bằng Go giống Jinja2 từng byte;
  `t_h_pages.py` 35/35 cả 2 bản (Python có 3 ô `xfail` = FIX-01/02); test chéo `x_db.py` 12/12 (Python ↔ Go cùng thư mục
  dữ liệu, DB 0.16, RESET_AUTH); `go test` (auth IP/Origin đối chiếu Python, db, jinja, jsonx, i18n đối chiếu Python);
  build amd64 / arm64 / **armv7** (CGO_ENABLED=0, ~11 MB). Đo thô (chỉ trang, chưa Docker): khởi động 40 ms, RAM 19 MB (Python 85 MB).
  Gài lỗi thử (đều bị test bắt, đã trả lại): M1 Origin "null" được cho qua; M2 bỏ X-Forwarded-Host; M3 chỉ kiểm Origin cho PUT;
  M4 bỏ cột `session_ver` trong migration.
  Chưa làm: `/` khi đã đăng nhập (cần phiên — bước 1.3; HTML đã kiểm bằng so Jinja2), bước 0.1 / 0.2 / 0.4 (chủ repo xem mục 3.6),
  CI cho Go (đợt 5.1 — sửa `.github/workflows` cần quyền workflow). Tiếp theo: **1.3** (Argon2, cookie itsdangerous, khoá IP, setup).
- 2026-12-18 (phiên 3): **bước 1.3 xong**. `internal/auth` (Argon2id tham số argon2-cffi, cookie itsdangerous `URLSafeTimedSerializer`
  — chuỗi ký GIỐNG itsdangerous từng byte cùng thời điểm, đọc được cả payload nén `.`; TOTP + mã dự phòng khi đăng nhập; khoá IP
  bền vững; `SessionUser` (session_ver, disabled, đúng chữ hoa thường); Quản trị đầu tiên trong BEGIN IMMEDIATE), `internal/users`
  (`ValidateUsername`), `httpapi/body.go` (đọc thân JSON + lỗi 422 cùng dạng Pydantic v2), `httpapi/auth_login.go`
  (`/api/auth/setup|login|logout`), trang `/` mở khi có phiên. Sửa luôn: FIX-03, FIX-04, FIX-05, FIX-06.
  Đã test thật: `t_a_auth.py` 60/60 cả 2 bản (Python 3 ô xfail = FIX-03/04/05), `cross/x_auth.py` 10/10 (mật khẩu, cookie,
  khoá IP chéo Python ↔ Go cả 2 chiều), `go test` đối chiếu argon2-cffi / itsdangerous / `totp_now` / `totp_uri` / `_hash_code`
  của Python + véc-tơ RFC 6238. Gài lỗi thử (đều bị bắt, đã trả lại): M5 bỏ kiểm `session_ver`; M6 TOTP cho dùng lại mã;
  M7 khoá sau 6 lần; M8 bỏ kiểm bảng users trống trong giao dịch (12 yêu cầu song song → 12 Quản trị); M9 bỏ kiểm chữ ký cookie.
  Chưa làm: thông báo "IP bị khoá" (hook `Server.OnSecurity`, gắn ở đợt 3); Token Bearer trong đăng nhập (1.6). Tiếp theo: **1.4**.
- 2026-12-19 (phiên 4): **bước 1.4 xong**. `httpapi/auth_security.go`: `/api/auth/me|security`, `/api/auth/2fa/setup|enable|disable|backup-codes`,
  `/api/auth/password` (thu hồi phiên khác của người đó, cấp cookie mới 30 ngày), `requireUser` (phiên + vai trò; kiểm đăng nhập
  TRƯỚC khi đọc thân như FastAPI → chưa đăng nhập + thân sai = 401). `internal/users`: `Roles`, `RoleAllows`, `DeniedDetail`
  (port đủ bảng quyền luôn; `go test` so với `role_allows` / `denied_detail` của Python trên 1.900 tổ hợp vai trò × method × route).
  `internal/qr`: bộ mã QR tự viết (không thêm thư viện) cho ra SVG GIỐNG HỆT segno từng byte — cùng chọn phiên bản, tự nâng mức
  sửa lỗi, cách tính điểm phạt mặt nạ riêng của segno; bảng số sinh từ `segno.consts`; `go test` so ~700 chuỗi, 38+ phiên bản QR.
  Sửa luôn: FIX-07, FIX-08. Đã test thật: `t_a_security.py` 62/62 cả 2 bản (Python 3 ô xfail = FIX-07/08), `cross/x_security.py`
  14/14 (2FA bật ở bản này → bản kia hỏi mã, nhận mã dự phòng, chặn bước TOTP đã dùng; đổi mật khẩu ở bản này → phiên bản kia cấp
  hết hiệu lực, cả 2 chiều), chạy lại toàn bộ `run.sh` → ALL PASSED. Gài lỗi thử (đều bị bắt, đã trả lại): M10 đổi mật khẩu không
  thu hồi phiên; M11 tắt 2FA không kiểm mật khẩu (lần đầu KHÔNG bắt được → sửa test dùng mã dự phòng hợp lệ + mật khẩu sai);
  M12 tạo mã dự phòng không kiểm mã; M13 bật 2FA không kiểm mã; M14 bỏ khoá IP khi đổi mật khẩu; M15 `RoleAllows` bỏ `$` + cho
  mọi POST (33 lỗi). Chưa làm: gửi thông báo `sec_2fa_off` / `sec_pw_changed` (hook `OnSecurity`, đợt 3). Tiếp theo: **1.5**.
- 2026-12-19 (phiên 5): **bước 1.5 xong**. `httpapi/users_admin.go`: `/api/users` (+ thêm / sửa vai trò / khoá / đặt lại mật khẩu,
  thu hồi phiên người bị sửa, tự sửa mình thì giữ đăng nhập), `/api/users/delete`, `/api/audit?limit=&user=` (đọc `limit` như
  Pydantic: `" 2 "`, `"2.0"`, `"1_0"` được; `"2.5"`, `"1e3"` → 422 `int_parsing`), `sessionOnly` (có header Bearer → 403).
  `users`: `Public` (thứ tự khoá như Python), `ActiveAdmins`, `ValidateRole`, `MaxUsers`. `jsonx.Ordered` có `MarshalJSON` (giữ thứ
  tự khoá khi trả JSON). Sửa khác biệt driver: modernc/sqlite tự đổi cột khai báo `TIMESTAMP` (`created_at`, `audit_log.ts`…)
  thành `time.Time` → `QueryRows` trả lại chuỗi như sqlite3 của Python. Sửa luôn: FIX-09.
  Bảng quyền tự động `t_r_matrix.py` (R-matrix-01): lấy MỌI route từ `/openapi.json` của một máy chủ Python chạy song song;
  chưa đăng nhập → mã giống Python; Chỉ xem / Cập nhật ô bị cấm (theo `role_allows`) → 403 đúng câu; ô được phép → không 401/403
  (GET mọi vai trò + POST của Cập nhật; hết giờ chờ = đã qua kiểm tra quyền); route bản Go chưa có (404) được bỏ qua và đếm
  (hiện 14 / 119 route đã chuyển). Cột Token thêm ở 1.6, WebSocket (R-matrix-02) khi có WebSocket.
  Đã test thật: `t_r_users.py` 78/78 cả 2 bản (Python 1 ô xfail = FIX-09), `t_r_matrix.py` Python 380/380 (119 route),
  Go 36/36 (14 route), `cross/x_users.py` 14/14 (`/api/users` + `/api/audit` GIỐNG HỆT từng byte giữa 2 bản trên cùng dữ liệu,
  tài khoản / phiên tạo ở bản này dùng ở bản kia, cả 2 chiều), toàn bộ `run.sh` → ALL PASSED (~50 giây).
  Gài lỗi thử (đều bị bắt, đã trả lại): M16 bỏ "còn ≥ 1 Quản trị"; M17 sửa tài khoản không thu hồi phiên; M18 `/api/users` nhận
  Token; M19 `requireUser` bỏ kiểm vai trò (bị cả `t_r_users` lẫn bảng quyền bắt); M20 cho tự xoá mình.
  Lưu ý: lần đầu FIX-09 dùng nano giây → hỏng (số > 2^53 đọc từ cookie JSON bị làm tròn) — test bắt được, đổi sang micro giây.
  Tiếp theo: **1.6** (API Token, `/api/health`, `/docs`, `/openapi.json`).
- 2026-12-19 (phiên 6): **bước 1.6 xong → hết đợt 1**. `tokens` (gói mới): lưu / đọc setting `api_tokens` giữ nguyên thứ tự khoá
  và số của bản Python (`jsonx.Loads` có thứ tự + `json.Number`, `jsonx.PyFloat`), `Create` / `Delete` / `Verify` (hằng thời gian
  so mã băm, hết hạn, giới hạn IP, `ScopeAllows` + `_NEVER` + `_UPDATE_POST` y hệt regex Python), `ParseIPs` / `ParseNetwork`
  giống `ipaddress.ip_network(strict=False)` (netmask / hostmask, zone, IPv4-mapped, cách viết IPv6 gọn), ghi `last_used` tối đa
  1 lần / 30 s. `httpapi/auth_tokens.go`: `tokenUser` (= `token_user`: IP đang khoá → 429 + `Retry-After`; sai → 401 +
  `WWW-Authenticate`, tính vào khoá IP; thiếu quyền → 403), `requireUser` xét Token TRƯỚC cookie (như Python), `/api/tokens`
  (+ `/delete`; audit `token_create` / `token_delete`, hook `OnSecurity("sec_token_new")`), `/api/health` (Docker chưa có → 
  `degraded` + `error`, gắn `Server.Apps` ở đợt 2). `body.go` thêm `kInt` (int lax của Pydantic). `httpapi/docs_api.go`:
  `/openapi.json` (cookie trước, rồi Token), `/docs` (ngôn ngữ ?lang / cookie / Accept-Language, địa chỉ ví dụ theo
  `FORWARDED_ALLOW_IPS` + `X-Forwarded-Proto` như uvicorn) — xem mục 3.6 về ảnh chụp lược đồ. Không thấy lỗi Python mới (không FIX).
  Đã test thật: `t_r_tokens.py` 75/75 cả 2 bản, `t_h_docs.py` 17/17 cả 2 bản, `t_r_matrix.py` thêm cột Token read / update / full
  (ô bị cấm → mã + câu GIỐNG máy Python tham chiếu): Python 671/671 (119 route), Go 89/89 (18 route), `cross/x_docs.py` 21/21
  (Token chéo 2 chiều, `/api/tokens` giống từng byte, `/openapi.json` + `/docs` giống từng byte ở 8 kiểu request), `go test`
  (`tokens` so `parse_ips` / `scope_allows` / `min_scope` với Python thật), toàn bộ `run.sh` → ALL PASSED.
  Gài lỗi thử (đều bị bắt, đã trả lại): M21 bỏ kiểm phạm vi quyền (6 lỗi); M22 bỏ giới hạn IP; M23 Token sai không tính khoá IP;
  M24 bỏ chặn IP đang khoá; M25 bỏ hạn dùng; M26 `/api/health` coi Token lỗi là đã đăng nhập; M27 `sessionOnly` nhận Token;
  M28 nhận Token bất kỳ (11 lỗi); M29 `/docs` không cần đăng nhập; M30 tin `X-Forwarded-Proto` từ mọi nơi.
  Tiếp theo: **đợt 2 / bước 2.1**.
- 2026-12-19 (phiên 7): **bước 2.1 xong**. `docker` (gói mới): client Engine API qua socket (`DOCKER_HOST` unix / tcp như
  docker-py), inspect giữ JSON thô. `apps`: `ListAll` = `list_all_apps` (CasaOS `x-casaos` đọc bằng yaml.v3 giữ thứ tự service,
  compose / Portainer / docker run / `--rm` / Swarm…, `manage_kind`, phiên bản từ nhãn OCI (bỏ nhãn Ubuntu), bộ đệm kiểm tra,
  Skip, `auto_hold`, is_self), `ByName`. `policy` (gói mới, = `update_policy.py`: parse / hold_reason / change_level /
  due_today). `backup.List`, `compose.DuplicateState` (phần đọc). Route: `/api/apps`, `POST /api/apps/{id}/{action}`,
  `/api/backups`; `/api/health` có tóm tắt app thật. Sửa luôn: FIX-10, FIX-11.
  Test Docker thật (`tests/parity/dockerfix.py` dựng 12 container mẫu: compose CasaOS 2 service + bản trùng khác nội dung,
  compose mất file, docker run có nhãn / cổng / mount AppData, `--rm`, Swarm, container phụ, `-amp-old`, chưa chạy, nhãn
  Ubuntu, `appmanager-pro`): `t_k_apps.py` 37/37 cả 2 bản, `cross/x_apps.py` (2 bản chạy cùng lúc trên cùng dữ liệu + Docker:
  `/api/apps`, `/api/backups` GIỐNG HỆT từng byte trừ `uptime`), `go test ./internal/policy` so ~220 trường hợp với Python thật
  (bắt được 1 lỗi của bản Go: ngày phát hiện hỏng). Bảng quyền: route chưa chuyển nay có thể trả 405 (cùng dạng đường dẫn với
  route đã có) → cũng được bỏ qua. Lưu ý: lúc khởi động bản Python tự đổi tên container `<tên>-amp-old` về `<tên>`
  (`recover_interrupted_sync`, bước 4.3) → dữ liệu mẫu tạo container đó SAU khi máy chủ chạy.
- 2026-12-19 (phiên 7): **bước 2.2 + 2.3 xong** (làm chung vì kiểm tra bản mới dùng kênh / tag ghim). `netx` (= `net.py`):
  client có bảo vệ (tạm dừng nguồn khi 429 / hết lượt, nhớ qua `net_blocks`; bảng `http_cache` CÙNG khoá / cột với bản
  Python; ETag GitHub; giới hạn song song mỗi nguồn; tài khoản registry: Basic khi xin token, JWT Docker Hub,
  `docker-config/config.json` + `DOCKER_CONFIG` lúc khởi động; `test_login`). `registry` (= `registry_checker.py`): HEAD
  trước, đối chiếu config digest, tag ghim / kênh / biến thể / beta, gợi ý tag, changelog GitHub (release → tag → compare
  → CHANGELOG.md → commits, bỏ checksum), lưu `update_cache` giữ `first_seen`. Route: `/api/updates/check`,
  `/api/apps/{name}/check|details|versions|channel-preview|prefs`, `/api/image-tags`, `/api/system/api-status` (+ `/resume`),
  `/api/system/api-cache/clear`, `/api/system/registry-logins` (+ `/delete`). Chưa: kiểm tra lúc khởi động / theo lịch
  (3.1), thông báo bản mới (3.2 — `Checker.OnChecked`).
  Test: internet giả `tests/parity/fakenet.py` (proxy CONNECT + CA tự ký, registry / Docker Hub / GitHub giả) +
  `cross/x_registry.py` 111/111 (2 bản: câu trả lời VÀ request ra ngoài giống nhau, MỌI cột `update_cache` giống),
  `go test ./internal/registry` so hàm thuần với Python thật. Gài lỗi 7 chỗ (bỏ HEAD trước, bỏ bộ đệm tag Hub, bỏ tạm dừng
  429, bỏ kiểm tra cùng major, bỏ lọc dòng chỉ có hash, bỏ so config digest, đổi khoá `first_seen`) → đều bị bắt.
  Không thấy lỗi mới của bản Python ở phần này.
- 2026-12-19 (phiên 8): **bước 2.4 xong → hết đợt 2**. `docker/logs.go` (log: tách khung như docker-py, TTY đọc theo khối;
  stats / info / df giữ số nguyên lớn), `logs` (= `logs.py`: khoảng / tìm / mức / ANSI / tải luồng ≤ 50 MB; xử lý chữ giống
  hệt Python: giải mã UTF-8 "replace" theo đoạn hỏng dài nhất, `splitlines`, `lower` (İ, Σ cuối từ), `isspace`, `\b` + re.I
  Unicode của `re` (ſ = s, ı / İ = i, chữ Unicode là \w)), `monitor` (= `system_monitor.py` + `get_docker_disk_usage`,
  `round` / `format_bytes` như Python). Route: `/api/apps/{name}/logs` (+ `/download`, ghi nhật ký `logs_download`),
  `/api/system/history`, `/api/system/storage`, WebSocket `/ws/logs/{id}` (150 dòng cuối + theo dõi, hàng đợi ≤ 2000, lỗi
  → "[AppManager Pro] Stream closed: …"), `/ws/task-manager` (2 giây / lần); kiểm quyền WebSocket = `verify_websocket_user`
  (4401 / 4403). Tham số query int theo kiểu lax của Pydantic (`queryInt`: " 1_000.00 " hợp lệ, số rất lớn trả lại nguyên
  văn). Sửa luôn: FIX-12. Sửa lỗi bản Go phát hiện nhờ test chéo: lỗi 422 trả khoá theo thứ tự chữ cái (map) thay vì
  `type, loc, msg, input` như FastAPI → `verr` giữ thứ tự (ảnh hưởng mọi lỗi 422 đã chuyển trước đó). Chưa: lấy mẫu CPU/RAM
  5 phút vào `resource_samples` (lịch, bước 3.1 — bảng + API đọc đã có), `/ws/update*`, `/ws/deploy` (đợt 4).
  Test Docker thật: `t_l_logs.py` 56/56 cả 2 bản (Python 1 ô xfail = FIX-12; dữ liệu `tests/parity/logfix.py`: container
  log có lỗi / Traceback / mã màu / Unicode / byte hỏng / `\r` / stderr, container TTY, container tự thoát),
  `cross/x_logs.py` 41/41 (2 bản cùng lúc: `/logs` 16 bộ lọc + 4 lỗi, thân file tải về, history, storage, chữ nhận qua
  `/ws/logs` + mã đóng GIỐNG HỆT; task-manager cùng khoá / kiểu / trường cố định), `go test ./internal/logs ./internal/monitor`
  so ~400 chuỗi (có ngẫu nhiên) với Python thật. Gài lỗi 12 chỗ (bỏ ánh xạ İ/ı, ſ, Σ cuối từ, \x1c–\x1f là khoảng trắng,
  đoạn UTF-8 hỏng dài nhất, splitlines chỉ \n \r, chữ Unicode không phải \w, bỏ kiểm Origin WebSocket, tail 100, kẹp 24 giờ,
  tải về giữ mã màu, bỏ dòng tiếp nối Traceback) → đều bị bắt (kẹp 24 giờ lúc đầu sống sót → thêm mẫu 100 giờ trước).
  Lưu ý: Docker (json-file) tự đổi byte UTF-8 hỏng thành U+FFFD trước khi AppManager đọc → phần "replace" chỉ test bằng unit.
  Tiếp theo: đợt 3 / bước 3.1.
- Phiên 9 (2026-12-19) — **bước 3.1 xong**: gói `sched` (= APScheduler 3 với mặc định của AppManager: `IntervalTrigger` lần đầu
  sau 1 chu kỳ, `CronTrigger` giờ máy — gồm đúng lúc này, giờ không tồn tại khi đổi giờ mùa hè → cùng thời điểm (02:30 →
  03:30), giờ lặp → lần đầu; trễ > 1 s bỏ lượt, 1 phiên bản / job, thay job cùng id). Job: `periodic_check` (1–168 giờ),
  `auto_update_job` (5 phút, `due_today` + `last_auto`; phần cập nhật thật gắn `Server.UpdateApp` ở đợt 4),
  `resource_sampler` (5 phút, xoá mẫu > 7 ngày), `auto_prune_job` (ngày / tuần / tháng, giờ hỏng → 04:00; hành động dọn
  gắn `Server.AutoPrune` ở 3.8), kiểm tra lúc khởi động (sau 4 s: AppManager rồi tất cả nếu bộ đệm trống / > 1 giờ / giờ
  không múi). Route: `GET/POST /api/settings` (kẹp / mặc định / HH:MM / int lax giống Pydantic, `auto_prune_next_run`,
  ghi nhật ký `settings_saved`, lưu xong đặt lại lịch), `GET /api/history/{id}/log`. `db.PublicSettings` giữ thứ tự khoá
  như Python. Sửa luôn: FIX-13, FIX-14. Sửa lỗi bản Go phát hiện nhờ test chéo: `encoding/json` luôn viết U+2028 / U+2029
  thành `\u2028` / `\u2029` còn Starlette để nguyên → `writeJSON` trả lại ký tự thật (ảnh hưởng MỌI API đã chuyển).
  Test: `t_s_settings.py` 26/26 cả 2 bản (Python 1 ô xfail = FIX-14; 4 ô Docker thật: kiểm tra lúc khởi động),
  `cross/x_settings.py` 13/13 (GET / POST 8 bộ giá trị gồm 422 / log lịch sử, GIỐNG HỆT từng byte), `go test ./internal/sched`
  so `CronTrigger` thật của APScheduler (Europe/Berlin, qua 2 lần đổi giờ; lỗi của APScheduler 3 + zoneinfo bỏ qua 1 ngày
  ngay sau khi đổi giờ mùa hè → bản Go đúng, ghi ALLOWED_DIFF), chạy 1 phiên bản / bỏ lượt trễ / thay job (`-race`).
  Gài lỗi 4 chỗ (giờ dọn mặc định 03:00, bỏ cờ hằng tháng, ngưỡng bộ đệm cũ 24 giờ, bỏ sửa U+2028) → đều bị bắt (ngưỡng
  24 giờ chỉ bị bắt khi có Docker). Chưa test hộp đen: `resource_sampler` (5 phút), vòng `auto_update_job` (chưa có bước
  cập nhật thật). Chưa chuyển: `collect_self_update_result` trong `GET /api/settings` + job `self_update_result`,
  `compose_snapshot` (đợt 4), `notify_*` (3.2), `servers_watch` (3.6), `vuln_scan` (3.7).
  Tiếp theo: đợt 3 / bước 3.2.
- Phiên 9 (tiếp) — **bước 3.2 xong**: gói `notify` (= `notify.py`): kênh lưu ở setting `notify_channels` (JSON giống
  `json.dumps` từng byte, thứ tự khoá như dict Python), `upsert` (giá trị cấu hình = `str(v).strip()` của Python — số thực
  `1.0`, `True`, dict / list theo `repr`; bí mật để trống = giữ; kiểm tra bắt buộc / URL / Email / Apprise / mã hoá cùng câu
  lỗi), che bí mật (`has_…`), `notify_known_events` (sự kiện mới tự bật 1 lần), giờ im lặng (để dành `notify_deferred` →
  gửi gộp `digest`), hàng đợi 1 luồng gửi lần lượt + thử lại 3 lần (nghỉ 2 / 4 / 6 s, 4xx khác 429 thì thôi), `last` của
  kênh, tin kiểu điện thoại (`native`, Bark / Web Push), riêng tư, ngôn ngữ (en / vi + file `static/i18n`), nguồn sự
  kiện: lịch sử cập nhật (`db.HistoryHook`), bản mới sau kiểm tra (`Checker.OnChecked`), bảo mật (khoá IP / tắt 2FA /
  đổi mật khẩu / Token mới — dữ liệu đúng như Python), app gặp sự cố (2 phút), ổ đĩa (1 giờ), gửi tin để dành (5 phút).
  15 kênh HTTP gửi thật (Telegram, Discord, Slack, Teams, Google Chat, Mattermost, Matrix, Signal, ntfy, Gotify, Bark +
  AES-CBC, Pushover, Pushbullet, Apprise, Webhook + HMAC + AES-256-GCM). Email / Web Push: bản Go báo "chưa có" (3.3).
  Route: `GET /api/notify`, `POST /api/notify/channels` (+ `/delete`), `/api/notify/test`, `/api/notify/settings`.
  `body.go` thêm kiểu `list[str]` (lỗi 422 theo từng phần tử) và dict giữ thứ tự khoá. Không có lỗi bản Python mới (FIX).
  Test: `go test ./internal/notify` — `TestBuildMatchesPython` dựng `httpx.Request` thật của `_send` cho 22 kênh × 12 sự
  kiện × en / vi × riêng tư → URL / header / thân GIỐNG TỪNG BYTE (gồm Bark / Webhook mã hoá với nonce cố định),
  `TestEventSourcesMatchPython` chạy 50 bước trên `notify.py` thật (lịch sử, bản mới 35 app / báo lặp / dữ liệu hỏng,
  giờ im lặng + gửi gộp + qua đêm / giờ bằng nhau / chữ số Unicode, 9 vòng sức khoẻ container, ổ đĩa ≥ ngưỡng / 24 giờ)
  so lời gọi `notify()` + tin xếp hàng + setting `notify_*`. Hộp đen `t_n_notify.py` 35/35 cả 2 bản: 16 cấu hình gửi thử
  thật qua internet giả (`fakenet`, thêm api.telegram.org / api.pushover.net / api.pushbullet.com / ntfy.sh / api.day.app /
  hook.test), giải mã Bark / Webhook bằng `app/core/aes.py`, HMAC, thử lại 500 (3 lần, ≥ 12 s) / 404 (1 lần), 17 lỗi 400 +
  6 lỗi 422, sự kiện bảo mật (Token có `{scope}` trong tên, đổi mật khẩu tiếng Việt, khoá IP), riêng tư, cài đặt, `ui_lang`,
  `notify_known_events`, nhật ký. `cross/x_notify.py` 26/26 (2 bản cùng dữ liệu: 9 lần lưu kênh + 4 lần lưu cài đặt cho
  CÙNG phản hồi và CÙNG chuỗi JSON trong DB; đọc dữ liệu cũ / hỏng giống nhau). Gài lỗi 19 chỗ (giờ im lặng 2 biên, crash
  +2, 30 dòng, "+N app khác", mã thoát 143, "vẫn lỗi", vừa khởi động lại chưa hồi phục, tin quan trọng vượt giờ im lặng,
  ngưỡng ổ đĩa ≥, gộp tin, không thử lại khi 4xx, `has_…`, giữ bí mật cũ, `ui_lang` 1 lần, `?` trong câu khoá IP…) → đều bị
  bắt (4 chỗ lúc đầu sống sót → thêm kịch bản). Chưa test: gửi tới dịch vụ thật (Telegram / Discord… thật), Email + Web Push
  (3.3), `app_unhealthy` trên Docker thật (logic so với Python bằng danh sách container giả).
  Tiếp theo: đợt 3 / bước 3.3.
- Phiên 9 (tiếp) — **bước 3.3 xong**: gói `webpush` (= `webpush.py` + `ec256.py`): P-256 bằng `crypto/ecdh` + ECDSA
  RFC 6979 low-s tự viết (chữ ký giống `ec256.sign` từng byte), RFC 8291 aes128gcm, VAPID (JWT ES256, khoá trong
  `webpush_vapid` giữ nguyên dạng `{d hex, public, created}` → khoá Python dùng tiếp, thiết bị không phải đăng ký lại),
  thiết bị trong `webpush_subs` (tối đa 50, cùng endpoint thì thay, 404 / 410 → tự xoá, lỗi khác → `last_error`),
  `badge` / `url` / `tag` / Urgency như Python. Route `GET /api/notify/webpush`, `POST …/subscribe|delete|test` (kênh
  "Web Push" tự tạo, nhật ký `webpush_subscribe` / `webpush_delete`). Email (`notify/email.go`, `net/smtp`): none /
  STARTTLS / SSL (20 s), đăng nhập giống smtplib — CRAM-MD5 → PLAIN → LOGIN trong số máy chủ quảng bá, cách bị từ chối
  thì thử cách kế tiếp trên CÙNG kết nối (`net/smtp` gửi `*` rồi QUIT nên tự viết lệnh AUTH qua `Client.Text`), PLAIN /
  LOGIN có câu trả lời đầu tiên; câu lỗi do máy chủ trả mã giống hệt smtplib (`(535, b'…')`, `{'x@y': (550, b'…')}`,
  `(553, b'…', 'a@b')`, `(554, b'…')`); người nhận bị từ chối một phần → `refused: …`; thư giống `EmailMessage`
  (thứ tự header, `Message-ID …@appmanager-pro`, 7bit / 8bit / quoted-printable / base64 chọn đúng luật của Python);
  header có CR / LF bị từ chối TRƯỚC khi kết nối như Python (Go `net/smtp` không tự chặn → nếu thiếu sẽ chèn được
  header). Không có lỗi bản Python mới (FIX). Test: `go test ./internal/webpush` (véc-tơ RFC 8291 phụ lục A + RFC 6979,
  so `ec256` / `encrypt` / `vapid_headers` Python từng byte, gửi tới dịch vụ push HTTPS giả → giải mã kiểm `badge` / Urgency),
  `go test ./internal/notify` (TestEncodeTextMatchesPython, chặn xuống dòng trong header). Hộp đen `t_n_webpush.py`
  33/33 cả 2 bản: dịch vụ push giả trên đúng tên miền (fakenet thêm fcm.googleapis.com, web.push.apple.com, Mozilla,
  Windows, push.test + chứng chỉ cho localhost / 127.0.0.1), trình duyệt giả (`pushdev.py`) giải mã + kiểm VAPID,
  sự kiện bảo mật → Urgency high, tối đa 50; máy chủ SMTP giả `smtpfix.py` (none / STARTTLS / SSL có kiểm chứng chỉ, ghi
  lệnh + thư): 15 tình huống Email. `cross/x_webpush.py` 13/13 (khoá VAPID Python → Go và Go → Python, thiết bị đăng ký
  ở Python nhận tin do Go gửi, 6 thao tác cho cùng phản hồi + cùng JSON lưu, Email cùng cách gửi). Gài lỗi 14 chỗ
  (404 / 410, Urgency, tạo kênh, tối đa 50, thứ tự đăng nhập, câu trả lời đầu của LOGIN, chặn header, từ chối một phần,
  ngưỡng 78 byte, id của Gửi thử, 404 khi xoá, STARTTLS, `badge` âm, `b'…'`) → đều bị bắt. Chưa test: gửi push thật tới
  FCM / Apple / Mozilla (sandbox không ra mạng; dạng request giống Python từng byte), máy chủ thư thật (Mailpit / Gmail).
  Tiếp theo: **đợt 3 / bước 3.4**.
- 2026-12-19 — **bước 3.4 xong**: SSO / OIDC (`internal/oidc`: `config.go` cấu hình + kiểm tra + `provider_kind` / `role_for` /
  `safe_username`, `flow.go` discovery (bộ đệm 1 giờ, `Fetch` hook cho test) + `test` + cookie state ký HMAC bằng
  `session_secret` (cùng định dạng Python → đăng nhập bắt đầu ở bản này hoàn tất được ở bản kia) + `start` (URL `urlencode`
  giống từng byte), `verify.go` RSA PKCS#1 v1.5 RS256/384/512 (khoá ≥ 2048 bit), JWKS tải lại 1 lần khi không khớp (xoay
  khoá), thuật toán khác chỉ nhận khi token endpoint HTTPS, `none` luôn từ chối, kiểm iss / aud / azp / exp / iat (lệch 120 s)
  / nonce / sub, đổi code (Basic `quote(safe="")` hoặc `client_secret_post`), userinfo chỉ khi cùng `sub`) + liên kết Home
  OS (`internal/homeos`: vé `v1.<b64url JSON>.<b64url HMAC>`, ≤ 120 s, lệch 30 s, nonce 1 lần, `safe_next`). Gói `pyx`
  mới: các hàm Python hay dùng (`str()`, `repr()`, `strip()`, `quote`, `urlencode`, `urlparse`, `urlsafe_b64decode` dễ
  dãi). Route `GET /api/auth/oidc/status|login|callback`, `GET|POST /api/sso`, `POST /api/sso/test`, `GET /api/auth/homeos`,
  `GET|POST /api/homeos-link`, `POST /api/homeos-link/secret` (`sso_api.go`, `homeos_api.go`): tạo / gắn tài khoản, trùng
  tên, `auto_create`, vai trò `none`, tài khoản bị khoá, đồng bộ vai trò (không hạ Quản trị cuối), khoá IP (lỗi SSO không
  tính; sai chữ ký vé Home OS thì tính), redirect `quote` như Starlette, cookie `amp_oidc` / phiên như Python. Sửa luôn:
  FIX-15. Test: `go test ./internal/oidc` (so Python thật: 19 issuer, 3 chuỗi lưu, nhà cung cấp, vai trò, tên, scope, 31
  claims, 8 RSA, 23 chữ ký với khoá RSA tạo trong Go, cookie state), `go test ./internal/homeos` (39 vé × cấu hình +
  15 `next`, chạy lần lượt nên kiểm cả vé dùng lại). Hộp đen `t_o_sso.py` 76/76 cả 2 bản: nhà cung cấp OIDC giả
  `ssofix.py` trên https://sso.test (discovery / JWKS / token kiểm PKCE + redirect_uri + secret / userinfo, khoá RSA của
  openssl, ký bằng `pow`), Home OS ký vé bằng HMAC trong test. `cross/x_sso.py` 11/11 (cấu hình lưu ở 2 bản giống từng byte,
  đăng nhập bắt đầu Python → hoàn tất Go và ngược lại, tài khoản SSO tạo ở Python đăng nhập lại ở Go theo `sub`, mã Home OS
  tạo ở Go dùng được ở Python). Gài lỗi 16 chỗ (tải lại JWKS, lọc `kid`, lệch giờ, `client_secret_post`, `sub` của
  userinfo, so state, không hạ Quản trị cuối, `link_existing`, xoá lỗi đăng nhập của IP, sai chữ ký vé tính khoá IP, độ
  dài nonce, vé dùng lại, chữ ký cookie, tài khoản bị khoá, `alg none`, chữ ký vé) → đều bị bắt. Chưa test: Keycloak /
  Authentik / Authelia / Google thật (sandbox không ra mạng; S-oidc-35), vé do Home OS thật ký (S-hos-21), HTTP issuer
  (proxy giả chỉ có HTTPS — phần ES256 qua HTTP nằm trong test đơn vị).
  Tiếp theo: **đợt 3 / bước 3.5**.
- 2026-12-19 — **bước 3.5 xong**: sao lưu / khôi phục cấu hình (`internal/cfgbak`: `cfgbak.go` thu thập theo phần (bảng users giữ
  thứ tự cột như `dict(sqlite3.Row)`, `SELECT *` của app_prefs), mã hoá scrypt N=2^15 r=8 p=1 (`x/crypto/scrypt`) +
  AES-256-GCM (`crypto/cipher`), AAD = `json.dumps(header, sort_keys=True, separators=(",", ":"))` dựng lại giống từng byte kể
  cả khoá lạ / số thực / chữ ngoài ASCII (số viết lại như Python: `1.0`, `1e2` → `100.0`, `-0` → `0`), file JSON thụt 1 dấu cách
  như `json.dumps(indent=1)`, kiểm tham số scrypt như OpenSSL (n luỹ thừa 2, n < 2^(16r), bộ nhớ ≤ 256 MiB → "Wrong password…"),
  base64 dễ dãi như `b64decode`; `restore.go` tóm tắt, kiểm Quản trị hoạt động / tên trùng, tự lưu bản hiện tại (0600, giữ 5),
  ghi trong 1 giao dịch). Route `GET /api/config/sections`, `POST /api/config/export|inspect|restore`,
  `GET /api/config/safety/{name}` (`config_api.go`; sau khôi phục: tài khoản registry → Docker, lịch chạy, bộ đệm SSO,
  `signed_out`). Gói `pyx` thêm `Int` (int() của Python) + `B64Decode`. Sửa luôn: FIX-16. Test: `go test ./internal/cfgbak`
  (46 file thử so với `decrypt` Python thật — file Go mở ở Python, file Python mở ở Go, phần đầu lạ, mọi lỗi; bố cục file;
  `summary` trên dữ liệu lạ). Hộp đen `t_b_config.py` 34/34 cả 2 bản (máy A đủ cấu hình → máy B mới: 2FA + chống dùng lại
  mã, vai trò, Token, SSO, registry → `docker-config/config.json`, quy tắc, cài đặt, bản tự lưu, file không có Quản trị
  dựng bằng `config_backup.encrypt`, quyền). `cross/x_config.py` 7/7 (cùng thư mục dữ liệu → `/api/config/sections` giống từng
  byte; file Python → khôi phục ở Go và ngược lại; bản tự lưu của bản này mở ở bản kia). Gài lỗi 14 chỗ → đều bị bắt.
  Chưa test: file `.ampbak` thật từ máy của chủ repo; armv7.
  Tiếp theo: **đợt 3 / bước 3.6**.
- 2026-12-19 — **bước 3.6 xong**: nhiều máy chủ (`internal/servers`: `servers.go` danh sách trong setting `remote_servers`
  (thứ tự khoá, `json.dumps` mặc định), `build` / `upsert` / `delete` (tên gộp khoảng trắng Unicode, so tên không phân biệt hoa
  thường, tối đa 20, Token để trống khi sửa = giữ), `normalize_url` giống `urlparse`; `call.go` gọi máy phụ qua `netx`
  (Bearer, Accept json, User-Agent multi-server, thân JSON như httpx, không theo chuyển hướng), `error_for` (401 → 424,
  3xx, 403, 404, 400 / 409 / 429 giữ, còn lại 502; `detail` = `str()` của Python), lỗi kết nối → câu của `_conn_error`
  (chứng chỉ / https tới máy HTTP thường, không kết nối được, hết giờ, 429 → tạm dừng nguồn), `probe` (`/api/jobs` rồi
  `/api/health`, bản < 0.17.0), `trim_app`; `watch.go` = `watch_once` (2 lần lỗi liền mới báo, `servers_down`, báo kết nối
  lại + thời gian mất, job `servers_watch` 3 phút / lần đầu sau 45 s). `netx.Stream` = `send(stream=True)` cho tải log máy
  phụ. `internal/jobs` = `jobs.py` (50 việc, log 200 000 ký tự, `_progress` từ log, `result` chỉ giữ giá trị đơn). Route
  `servers_api.go`: `/api/servers` (+ `/status`, `/test`, `/delete`), `/{id}/apps|check|update-all|apps/{name}/update|
  jobs/{job_id}|apps/{name}/{start,stop,restart}|apps/{name}/logs(/download)|backups(/restore)`, `GET /api/jobs(/{id})`.
  Sửa luôn: FIX-17. Test: `go test ./internal/servers ./internal/jobs` (`normalize_url`, `build`, `error_for` 20 mã, thời
  gian, phiên bản, `trim_app`, `_progress` 48 trường hợp so với Python thật; `watch_once` với máy phụ giả; vòng đời việc).
  Hộp đen `t_m_servers.py` 48/48 cả 2 bản (máy phụ giả ghi mọi request: kiểm tra dữ liệu, Token không trả về, header,
  proxy từng route, log lọc / giới hạn / tải luồng 350 KB, sao lưu + nhật ký, 8 kiểu lỗi máy phụ, không kết nối được, HTTPS
  tự ký / `verify_tls` tắt, 20 máy, 429 → tạm dừng, quyền). `cross/x_servers.py` 12/12 (máy chính Python + Go cùng thư mục
  dữ liệu ↔ máy phụ Python THẬT và Go THẬT: thêm / trạng thái / app / lỗi / Token bị xoá → 424 giống nhau). Gài lỗi 18 chỗ →
  đều bị bắt. Chưa test: hai máy thật khác nhau / Tailscale / reverse proxy thật; timeout thật (20–900 s);
  cập nhật từ xa tới máy phụ Go (route cập nhật của bản Go làm ở 4.4).
  Tiếp theo: **đợt 3 / bước 3.7**.
- 2026-12-19 — **bước 3.7 xong** (quét lỗ hổng, bộ nhớ đệm máy chủ, i18n máy chủ). `internal/vulnscan` = `vulnscan.py`:
  `vulnscan.go` (cài đặt `vuln_settings` kiểm dữ liệu giống `save_settings`, trạng thái, `trivy_info`, kiến trúc qua `uname`),
  `install.go` (binary lấy từ image `TRIVY_IMAGE` qua API Docker: pull → tạo container → chép `/usr/local/bin/trivy` từ tar →
  xoá container + image → tải DB → `--version`; armv7 tải GitHub release + SHA-256; gỡ), `results.go` (bảng `vuln_scans` +
  cột `allkeys`, `parse_report`, sắp xếp mức / có bản vá / mã, giữ 500 lỗi, quét theo image ID bỏ qua < 24 giờ, lỗi Trivy =
  dòng cuối stderr, quét toàn bộ xoá kết quả + chấp nhận của app đã mất, chấp nhận / bỏ chấp nhận `vuln_ack`, chỉ báo lỗi MỚI
  chưa chấp nhận, quét lại sau cập nhật qua `notify.AfterUpdate`). `docker/image_ops.go` = pull / tạo / xoá container, xoá
  image, chép file từ container. `db/caches.go` = `cache_stats` / `clear_update_notes` / `clear_resource_samples`. Route
  `vulns_api.go`: `/api/vulns` (+ `/{name}`, `/scan`, `/accept`, `/settings`, `/install`, `/uninstall`),
  `/api/system/caches` (+ `/clear`), job `vuln_scan` (hằng ngày / hằng tuần). i18n máy chủ đã có từ trước (`internal/i18n`
  `Languages` so với Python ở 1.x, `AMP_LANGS` trong trang, chữ thông báo `vuln_found` ở 3.2) → chỉ kiểm lại. Sửa luôn:
  FIX-18. Test: `go test ./internal/vulnscan` (`parse_report`, giới hạn, `results`, chấp nhận, `_keys`, cài đặt 8 giá trị
  thô + 7 bản vá so với Python thật; Trivy giả bằng script: quét, lỗi, bỏ qua, báo lỗi mới). Hộp đen `t_v_vulns.py` 29/29
  cả 2 bản: image `aquasec/trivy` GIẢ (busybox + script) trên registry cục bộ → cài hỏng (image không có / tải DB lỗi), cài
  được (thông tin, binary 0755 giống từng byte, image bị xoá), quét 1 app / lỗi Trivy / bỏ qua < 24 giờ, chấp nhận theo vai
  trò + Token, quét toàn bộ xoá app đã mất, gỡ, cài đặt + nhật ký, bộ nhớ đệm đếm / xoá từng loại. `cross/x_vulns.py` 6/6
  (cùng thư mục dữ liệu: kết quả / chi tiết / chấp nhận ghi bên này đọc bên kia giống từng byte). Gài lỗi 16 chỗ → đều bị
  bắt. Chưa test: Trivy THẬT (image `aquasec/trivy` thật + DB thật từ mirror.gcr.io — test của bản Python 0.26 đã làm, bản Go
  chưa), armv7 (GitHub bị chặn trong sandbox), lịch chạy đúng giờ (chỉ kiểm tra cấu hình job).
  Tiếp theo: **đợt 3 / bước 3.8**.
- 2026-12-19 — **bước 3.8 xong → đợt 3 xong** (thư mục Data, dọn SSD, compose lint). `internal/datasetup` = `data_setup.py`:
  `paths.go` (chuẩn hoá đường dẫn máy chủ, chặn thư mục hệ thống, `_covers`), `status.go` (container của chính AppManager theo
  hostname rồi tên `appmanager-pro`, mount hiện có, app compose đọc được / không), `scan.go` (quét nhanh + quét sâu chạy nền
  bằng container phụ `/:/host:ro`, network none, nhãn `appmanager-pro.helper=data-scan`), `apply.go` (kiểm thư mục, thêm / đổi
  mount), `host.go` = `_SCAN_SCRIPT` / `_CHECK_SCRIPT` viết bằng Go — container phụ chạy `amp data-scan` / `amp data-check`
  (lệnh con mới của `cmd/amp`) thay cho `python -c`. Route `setup_data.go`: `/api/setup/data-status|data-dismiss|data-scan|
  data-check|data-apply|data-update`. Dọn SSD: `docker/prune.go` (container / image dangling hoặc mọi image không dùng / build
  cache / volume), `monitor/prune.go` = `prune_docker_resources`, `POST /api/system/prune` + job dọn theo lịch
  (`run_auto_prune_job`: Lịch sử "Auto SSD cleanup" + `auto_prune_last`). Compose lint: `internal/compose` (`yamlnode.go` đọc
  cây yaml.v3 theo kiểu ruamel — alias, `<<`, khoá chỉ khớp chuỗi; `lint.go` / `lint_service.go` = `SERVICE_KEYS` / `*_KEYS`,
  ports, depends_on, gợi ý "Sửa thành …" bằng `pyx.GetCloseMatches` = `difflib.get_close_matches` từng byte kể cả autojunk;
  `lint_yaml.go` = lỗi cú pháp: khoá trùng theo đúng thứ tự dựng của ruamel, `%YAML 1.2`, nhiều tài liệu, tab, vị trí lỗi tự
  tìm vì dòng của yaml.v3 là "context mark"), `locate.go` = `locate_compose_error` (dùng ở đợt 4 cho `/compose/validate`),
  `POST /api/compose/lint` (> 512 K ký tự → rỗng). Test: `go test ./internal/compose` (136 compose mẫu so với Python thật,
  cho phép khác CHỮ của lỗi cú pháp khi cùng mã + dòng + cột; `locate_compose_error`), `./internal/datasetup` (đường dẫn,
  gốc gợi ý, 2 script quét so với Python), `./internal/pyx` (`get_close_matches`). So ngẫu nhiên 1.200 compose bị làm hỏng:
  phần còn khác chỉ là vị trí / mã lỗi cú pháp giữa libyaml và ruamel (ALLOWED_DIFF). Hộp đen `t_d_data.py` 32/32 cả 2 bản
  (D-lint-01…06 quyền + lỗi + giới hạn, D-prune-01…06 dọn thật image dangling (image có tag không dùng vẫn giữ) / container dừng / build cache / volume ẩn danh / nhật ký,
  D-data-01…20 container AppManager giả `appmanager-pro` chứa `amp` tĩnh: trạng thái, ẩn popup, quét nhanh / sâu thật, kiểm
  thư mục, lỗi nhập 400, quyền theo vai trò + Token). Gài lỗi 10 chỗ → đều bị bắt (4 chỗ lúc đầu lọt — giới hạn 512K, autojunk, lọc dangling, số volume — đã thêm test). Chưa test: thêm / đổi mount THÀNH CÔNG
  (cần container phụ tự cập nhật của bước 4.6 — hiện trả 500 "Cannot update AppManager: the self-update helper is not
  available in this build yet"), job dọn SSD chạy đúng giờ (chỉ gọi hàm trực tiếp), image Go thật phải có `amp` trong PATH
  cho container phụ quét sâu (làm ở đợt 5 khi viết Dockerfile), không có test chéo riêng (lint là hàm thuần đã so từng mẫu với
  Python; dữ liệu dùng chung chỉ có 1 setting `data_setup_dismissed`).
  Tiếp theo: **đợt 4 / bước 4.1**.
- 2026-12-20 — **bước 4.1 xong** (sao lưu / khôi phục cài đặt app + compose chạy tốt). `internal/backup` = `app_backup.py`:
  `scan.go` (`_is_config_file` / `_wanted_file` / `plan_backup_roots` / `_walk_wanted` — duyệt đúng thứ tự `os.walk`, đọc
  thư mục theo thứ tự của hệ thống file như `scandir`), `archive.go` (`create_backup`: file nén tar.gz mức 6, giữ quyền /
  chủ sở hữu / mtime / symlink / hardlink như `tarfile`, file mô tả `.json` giống từng khoá, giữ N bản, xoá), `extract.go`
  (`_safe_members` + giải nén kiểu `extractall(fully_trusted, numeric_owner)`), `restore.go` + `restore_backup.go`
  (`_restore_selected` / cả thư mục với bản cũ, `_restore_version`: gắn lại tag image cũ, `docker pull` theo digest rồi theo
  tag phiên bản, trả compose + `.bak`, `_set_compose_image`, `docker compose up --force-recreate --no-deps`; app docker run
  (`run_snapshot`) gắn ở 4.3 qua `Service.RunRestore`). `pyx.Realpath` = `os.path.realpath` 3.13, `pyx.ReadText` =
  `read_text` (UTF-8 chặt, CRLF → LF), `pyx.Suffix`. `compose.SetServiceImage` (chỉ sửa đúng dòng image — xem ALLOWED_DIFF).
  `internal/snapshot` = `compose_snapshot.py` (`save_good` / `get_good` / `rollback_compose_text` /
  `snapshot_running_apps`, job `compose_snapshot` 30 phút). `apps.ComposeCmd` = `compose_cmd` (+ khoá cho
  `ComposeProjects`). Route `backups.go`: `POST /api/backups/restore` (Docker không kết nối được → 500 như Python),
  `/api/backups/delete`. Sửa luôn: FIX-19, FIX-20. Test: `go test ./internal/backup` (cây mẫu ~500 file: chọn file + lý do bỏ
  qua giống từng dòng, `create_backup` 5 tình huống — kết quả + mô tả + danh sách mục file nén giống hệt, khôi phục chéo bản
  Python tạo ↔ bản Go tạo: cây thư mục + `.pre-restore` giống hệt khi Python khôi phục), `./internal/compose`
  (`_set_compose_image` 19 mẫu so với ruamel: dữ liệu YAML giống, bản Go chỉ đổi 1 dòng), `./internal/snapshot`. Hộp đen
  `t_b_backup.py` 22/22 cả 2 bản (Docker thật + registry cục bộ: chỉ thay file cài đặt, log / media giữ, trả image + compose,
  sửa image trong compose, image đã xoá → tải lại theo digest, không tải được → cảnh báo, bản chỉ có phiên bản, bản cũ cả thư
  mục, file nén không an toàn, app đang "restarting", lỗi nhập, quyền theo vai trò + Token, Docker mất kết nối, FIX-19/20).
  Gài lỗi 20 chỗ → đều bị bắt (3 chỗ lúc đầu lọt — "restarting", thư mục không có file cài đặt, nhánh docker run — đã
  thêm test). Chưa test: tạo bản sao lưu qua cập nhật thật (`create_backup` được gọi từ updater ở 4.2 — hiện chỉ test hàm),
  khôi phục app docker run (4.3), job `compose_snapshot` chạy theo lịch (chỉ test hàm `save_good` / `get_good`), container
  chạy bằng user khác root (chown khi không phải root).
  Tiếp theo: **đợt 4 / bước 4.2**.

- **4.2 (2026-12-20):** `internal/updater` = `updater.py` cho app **compose** (docker run = 4.3, container phụ tự cập nhật = 4.6).
  Thứ tự và chữ log khớp bản Python: khoá từng app, ghim tag (chỉ đổi dòng `image`, file `.bak`, bản `backups/<tên>/compose_*.yml`),
  sao lưu cài đặt, `docker compose pull` rồi `up -d --remove-orphans`, chờ khoẻ (`hc_limit`, cửa sổ `health_wait_seconds`),
  rollback 2 tầng (trả compose + gắn lại tag, giữ dữ liệu; vẫn hỏng thì khôi phục bản sao lưu), Lịch sử + `attach_update_log`.
  `POST /api/apps/{name}/update` (202, job, 409 khi đang chạy) gắn ở bước này vì progress đọc từ log của job; Update All và
  WebSocket vẫn ở 4.4. Tự cập nhật theo lịch gọi updater cho app compose (bỏ docker run — 4.3). Sửa luôn: FIX-21.
  Test: `go test ./internal/updater` **14/14** (so từng byte log thành công / pull lỗi / rollback tầng 1 / tầng 2 / tắt auto-rollback /
  healthcheck `starting` nới cửa sổ / restart-loop / khoá / đổi kênh / FIX-21; cụm chữ đối chiếu thẳng `updater.py`).
  `go test ./internal/httpapi` vẫn qua. Gài lỗi: đảo điều kiện rollback (`healthy` thay vì `!healthy`) → `TestRollbackTier1Log` đỏ, đã trả lại.
  Chưa test: Docker thật (`dockerd` không có trong máy build này) — U-comp trên registry cục bộ, app CasaOS hai project trùng tên container,
  `t_u_update.py` hộp đen. Chưa làm: docker run (4.3), helper tự cập nhật (4.6) — bấm cập nhật hai loại đó hiện báo
  "not available in this build yet" (chưa khớp log Python).
  Tiếp theo: **đợt 4 / bước 4.3**.

- **4.3 (2026-12-20):** `internal/runmgr` = `run_manager.py` cho cập nhật **docker run** + phục hồi sau sự cố.
  `Recreate` tạo lại từ inspect (chỉ giữ phần người dùng tự đặt), giữ container cũ dưới `<tên>-amp-old` tới khi bản mới khoẻ,
  rồi xoá bản cũ (giữ volume). `--rm` và container Swarm/K8s/Unraid/… (`external`) không đụng tới. Sidecar `--network container:`
  và `--link` được tạo lại; container không phải `run` chỉ bị cảnh báo. App đang dừng thì bản mới cũng để dừng.
  `updateRun` khớp chữ log / Lịch sử của `_update_run_app` (kể cả rollback "previous container", tầng 2 trả file cài đặt).
  Khôi phục bản sao lưu docker run đi qua `backup.RestoreRun` → `RecreateFromSnapshot`. Lúc máy chủ chạy, `Server.Start`
  gọi `Recover` trước lịch (bỏ qua app có `self-update-job.json`), ghi Lịch sử `recovery`. Sửa luôn: FIX-22, FIX-23, FIX-24, FIX-25, FIX-26.
  Tự cập nhật chính mình (docker run và compose) vẫn báo `self-update helper is not available in this build yet` — bước 4.6, không giả thành công.
  Test: `go test ./internal/runmgr` **7/7**, `./internal/updater` **24/24** (14 bài compose cũ + docker run, FIX-22…25),
  `./internal/backup` **3/3** (3 bài so với Python bị bỏ qua vì máy này không có Python — y như trước), `./internal/httpapi` **3/3**.
  Gài lỗi: đảo `if !rollback` thành `if rollback` trong `Recreate` → `TestRecreatePullRollbackStoppedAndSidecar` đỏ
  (rollback bị tắt dù cờ đang bật; container cũ bị giữ dưới tên `-amp-old`), đã trả lại.
  Chưa test: Docker thật (`dockerd` không có trong máy build này) — U-run-01…35 trên registry cục bộ, `t_run.py` / `t_recover.py` hộp đen.
  Khác nhỏ đã ghi ALLOWED_DIFF: khi `NetworkMode` không nằm trong `Networks`, mạng chính lấy tên nhỏ nhất (Python lấy mạng đầu theo thứ tự JSON; thứ tự đó mất sau khi giải map).
  Chưa làm: Update All + WebSocket (4.4), sửa compose / `body_from_yaml` / lệnh `docker run` (4.5), helper tự cập nhật (4.6).
  Tiếp theo: **đợt 4 / bước 4.4**.

- **4.4 (2026-12-20):** Update All + lịch + WebSocket. `SelectUpdateAll` bỏ app không có bản mới / không cập nhật được / nằm trong `update_all_excluded`; app thường trước, app của mình sau (giữ thứ tự gốc trong từng nhóm). `RunUpdateAll` phát đúng sự kiện `json.dumps` của Python (`init`, `app_start`, banner, log, `app_done`, `complete`); một app lỗi không chặn app sau; danh sách rỗng vẫn `init` rồi `complete` 0/0. `POST /api/update-all` (202, job, 409 `Update all is already running`), `POST /api/update-all/excluded`, `/ws/update/{name}`, `/ws/update-all`. Ngắt WebSocket không huỷ cập nhật (context nền). Lịch `auto_update_job` vẫn **bỏ `is_self`** như `scheduler.py`. Kết quả cập nhật đi vào thông báo qua `db.HistoryHook` (đã gắn từ đợt 3). Không có FIX mới.
  Test: `go test ./internal/updater` **29/29** (gồm `TestSelectUpdateAllOrderAndFilter`, `TestUpdateAllEvents` so từng byte, rỗng, `NormalizeExcluded`, lọc log job).
  Gài lỗi: đảo `append(regular, self…)` thành `append(self, regular…)` → `TestSelectUpdateAllOrderAndFilter` đỏ (`order self,web,db, want web,db,self`), đã trả lại.
  Chưa test: Docker thật — U-all / U-ws hộp đen.

- **4.5 (2026-12-20):** Sửa / lưu compose, deploy, gỡ, docker run → compose. `compose.Apply` khoá từng app (cùng khoá updater; câu bận là "being updated or changed"), sao lưu file (giữ 20, mới nhất trước), `docker compose up -d --remove-orphans`, theo dõi nền **sau khi nhả khoá** (cửa sổ `health_wait_seconds` kẹp 10–120, mặc định 25; còn ≥ 5 giây và đang chạy mới theo dõi). Đổi file hoặc app bận thì không trả compose cũ. Deploy: `POST /api/deploy/generate|validate`, `/ws/deploy` (chỉ Quản trị). Gỡ: kiểm tra image / mount dùng chung rồi xoá. `docker run` → compose: `GET/POST …/compose-convert`, `GET …/run-command`, `BodyFromYAML`. Apply của chính AppManager đi qua helper (4.6), không `up` tại chỗ. Không có FIX mới.
  Test: `go test ./internal/compose` **19 qua, 3 bỏ qua** (3 bài so ruamel — máy này không có Python), `./internal/runmgr` **11/11**, `./internal/httpapi` **3/3**.
  Gài lỗi: đảo `if busy || cur != raw` thành `if !busy && cur == raw` trong `Applier.watch` → `TestWatchDoesNotRestoreWhenBusyOrChanged` đỏ (`restored after file changed: ups=2`), đã trả lại.
  Lúc commit bước 4.5 chưa có trình sửa trực quan (`GET …/compose`, `to-yaml`, `to-ui`, `duplicates`) — làm ở đoạn dưới, cùng FIX-27…34. Ảnh OpenAPI vẫn chưa sinh lại. Chưa test Docker thật (C-apply trên dockerd).

- **4.6 (2026-12-20):** Helper tự cập nhật. `selfupdate.Trigger` ghi job đúng thứ tự khoá Python (extra trải ra **trước** `db_backup` / `db_name`), cửa sổ `max(90, min(300, int(health_wait)*4))` (lỗi → 120), lệnh container phụ `amp self-update-helper` (không còn `python -m`). Sao lưu DB lỗi thì **không** ghi job; `Run` lỗi hoặc nil thì xoá job. `collect` đổi tên file kết quả, xoá file **trước** khi ghi Lịch sử (giống Python), trong 20 phút hoặc helper còn sống thì không bịa dòng `failed`. Helper: pull lỗi thì trả compose và **không** `up`; rollback gắn lại tag rồi vẫn `up` dù gắn tag lỗi (giống helper Python, khác FIX-23 của updater); digest không gắn tag; `window` 0 trong job = 120; prune gọi `images.remove` thật; mất điện thì giữ container đang khoẻ, không thấy container thì ghi `Interrupted and no AppManager container could be found`; `Create` nil không được tính thành công; rollback docker run trả DB khi bản cũ không lên. `Finish` thử start một lần, chưa chạy thì giữ job và thoát 1. `guardSelfMounts` chặn mất thư mục Data hoặc socket Docker (cả `Binds` và `Mounts`). `Server.Start`: collect rồi mới recover. `GET /api/settings` cũng collect. Không có FIX mới trong commit 4.6 — 8 chỗ Python chưa tối ưu liệt kê dưới đã được **sửa ở đoạn kế** (FIX-27…34), không giữ nữa.
  Test: `go test ./internal/selfupdate` **19/19** (job JSON, xoá job khi lỗi, collect một lần / ân hạn / hết giờ, pull không up, rollback + retag, retag lỗi vẫn up, digest, window 0, prune, recover khoẻ / mất container, run-mode không có Create, trả DB, Finish, `WaitHealthy` cần 3 lần probe, sửa volume). `./internal/docker` **1/1** (`bindCovers`: đúng thư mục, con, cha; `/data/apple` không phủ `/data/app`).
  Gài lỗi: đảo `if ok` trước `maybePrune` trong `composeMode` thành `if !ok` → `TestHelperRollbackRetag` và `TestHelperPruneRemoves` đỏ (rollback bị coi là thành công / không xoá image cũ), đã trả lại.
  Chưa test: SU-01…22 trên Docker thật, **SU-23 / SU-24** (Python ↔ Go). Probe trong container mới vẫn là `python -c` — image Go đợt 5 phải có `python`, nếu không lần Python → Go sẽ rollback.
  Lúc commit 4.6, Go vẫn làm giống 8 chỗ dưới. Đã sửa ở đoạn kế — đừng viết lại cho khớp Python:
  1. Helper vẫn `compose up` sau khi gắn lại tag cũ thất bại (tag thường vẫn trỏ image mới). Updater thì đã chặn (FIX-23); helper thì không. → FIX-27
  2. File kết quả bị xoá trước khi ghi Lịch sử — ghi Lịch sử lỗi thì mất kết quả. → FIX-29
  3. Bấm tự cập nhật lần hai trong 20 phút ghi đè job cũ, không có dòng Lịch sử cho lần trước. → FIX-30
  4. Log ngoài của lần bấm cập nhật ghi đè nhật ký dài của helper bằng dòng ngắn "Helper launched". → FIX-31
  5. `compose_original` khi sửa file chỉ nằm trong bộ nhớ của helper. → FIX-32
  6. `window` 0 trong job được coi là 120. → FIX-33
  7. Image dạng digest không được gắn lại tag khi rollback, rồi vẫn `up`. → FIX-28
  8. Lệnh compose của helper không có `-p` (project). → FIX-34
  Tiếp theo lúc đó là đợt 5; trình sửa compose và 8 lỗi làm trước, chưa sang đợt 5.

- **Trình sửa compose + FIX-27…34 (2026-12-20):** `compose.ParseYAMLToUI` / `MergeUIIntoYAML` và `VisibleDuplicates` / `ResolveDuplicates`. HTTP (đăng ký trước `apply-status`, không đụng `POST /api/apps/{id}/{action}`): `GET /api/apps/{name}/compose`, `POST …/compose/to-yaml`, `POST …/compose/to-ui`, `POST …/compose/duplicates`. GET chỉ Quản trị (regex sẵn có, compose có secret). POST to-yaml / to-ui / duplicates không nằm trong `operatorPOST` nên cũng chỉ Quản trị / full — không sửa `users.go`. Run-mode: dựng compose từ inspect rồi parse. File thiếu → 404 `No docker-compose.yml found for this container`. Dump yaml.v3 **không** khớp byte ruamel (chú thích gắn vào node có thể còn; C-yaml vẫn ALLOWED_DIFF). Ảnh OpenAPI chưa sinh lại (không có Python).
  Sửa luôn: FIX-27 (retag lỗi + compose không đổi → không `up`), FIX-28 (digest + compose không đổi → không `up`, không bịa `latest`), FIX-29 (History lỗi thì trả file kết quả), FIX-30 (bấm lần hai: còn sống thì từ chối, đã chết thì ghi Lịch sử rồi mới thay job), FIX-31 (tự cập nhật thành công không gắn log ngắn "Helper launched"), FIX-32 (`compose_original` ghi vào job trước khi sửa file), FIX-33 (`window` 0 giữ 0), FIX-34 (`docker compose -p` và `--env-file stack.env` khi có project). Job thêm khoá `compose_project` (rỗng nếu không có nhãn) — ALLOWED_DIFF, helper Python bỏ qua khoá lạ.
  Khi file compose **đã đổi** mà retag lỗi hoặc image là digest, helper vẫn `up` (đúng FIX-23, không phải lỗi còn sót). Probe trong container mới vẫn `python -c`.
  Test: `go test` compose **21 qua, 3 bỏ qua** (lint / locate / set-image so Python — không có Python), selfupdate **24/24**, updater **30/30**, httpapi **3/3**, runmgr **11/11**, docker **1/1**. Cộng **90 qua, 0 fail, 3 bỏ qua**.
  Gài lỗi (đều bị bắt, đã trả lại): đảo `if !composeChanged` thành `if composeChanged` ở nhánh `Tag` lỗi trong `retagPrevious` → `TestHelperRetagFailUnchangedDoesNotUp` đỏ (`second up ran, ups=3`). Đổi `os.Rename(claimed, res)` thành `os.Remove(claimed)` khi History lỗi → `TestCollectHistoryFailRestoresResult` đỏ (`result was dropped after a failed history write`).
  Chưa test: Docker thật (không có dockerd) — C-apply, U-comp, SU-01…22, **SU-23 / SU-24**, CasaOS. Không làm đợt 5.
  Tiếp theo: **đợt 5** (image Go, CI, chạy hộp đen Docker).

- **Vá YAML trình sửa compose (2026-12-20):** không đổi thư viện. `goccy/go-yaml` và `go.yaml.in/yaml/v4` vẫn dump cả file (mất dòng trống hoặc chú thích cuối dòng) và lint đang bám số dòng yaml.v3. File dạng khối: `mergeSplice` / `EditComposeText` chỉ vá dòng hoặc khối vừa đổi (FIX-35). Khứ hồi form = đúng byte gốc, kể cả chú thích, dòng trống, ngoặc, anchor, chuỗi `|`, `${VAR}`. Không ghi mặc định `restart` / `scheme` / `index` / `category` (FIX-36). Giữ cờ volume `:Z`, `:cached`, `:ro,Z` (FIX-37). Env không có `=` giữ nguyên; khoá mật `=true` không thành checkbox (FIX-38). Title CasaOS sửa `en_us` nếu file đang dùng khoá đó, không thêm `en_US` (FIX-39). Đổi service mà form không khác bản vừa đọc thì `to-yaml` trả lại đúng chữ (frontend vẫn gọi API). Service `{…}` một dòng và file sinh mới (deploy, docker run → compose) vẫn dump yaml.v3 — ALLOWED_DIFF. Không nhúng ruamel.
  Test: `go test ./internal/compose` **25 qua, 3 bỏ qua** (3 bài so Python — không có Python; thêm 4 bài vá byte), `./internal/selfupdate` **24/24**, updater **30/30**, httpapi **3/3**, runmgr **11/11**, docker **1/1**. Cộng **94 qua, 0 fail, 3 bỏ qua**. Gài lỗi: đảo `if len(ops) == 0` thành `!= 0` trong `mergeSplice` → `TestMergeChangesOnlyTheImageLine` đỏ (`image was not changed`), đã trả lại.

- **yaml.v4 + soát merge (2026-12-20):** `gopkg.in/yaml.v3` (kho lưu trữ, chỉ vá bảo mật) đổi sang `go.yaml.in/yaml/v4` v4.0.0. API Node / Unmarshal / Encoder.SetIndent(2) giữ nguyên; không dùng `Dump` mới (đổi ngoặc và xuống dòng). Soát `mergeSplice`: sửa một trường của cổng/volume dạng map thì vá đúng dòng (`host_ip`, `type`, `bind` còn). `x-casaos` viết `{…}` mà title đổi thì dump cả file, không bỏ qua. Thêm/bớt một mục dạng map thì dump cả file để không mất khoá thừa (chú thích cả file có thể đổi — ALLOWED_DIFF). Danh sách ngắn vẫn chỉ vá dòng. `go test ./...`: **122 qua, 0 fail, 40 bỏ qua** (bỏ qua là bài cần Python). Compose **27 qua, 3 bỏ qua**. Gài lỗi: `else` gán `published` đổi thành `else if false` → `TestMergeLongPortKeepsExtraKeys` đỏ (`published not updated`, `host_ip` vẫn còn), đã trả lại.
- **Go 1.27.5 (2026-12-20):** `go/go.mod` nâng từ 1.26.0 lên 1.27.5 (ổn định mới nhất; 1.28 còn rc, không dùng). Toolchain tự tải. `go test ./...` và `go vet ./...` không có chỗ phải sửa — không hạ version. yaml vẫn `go.yaml.in/yaml/v4` v4.0.0 (tag mới nhất).
- **5.1 image Go + kênh beta (2026-12-20):** `Dockerfile.go` (alpine, binary tĩnh, Docker CLI + Compose, `HEALTHCHECK` = `amp healthcheck`, `python` giả chỉ để helper bản cũ dò `/login`). `tests.yml` thêm `go vet`, `go test`, build `linux/arm` GOARM=7, govulncheck. `auto_update.py` nâng Go, module trong `go.mod` và image trong `Dockerfile.go` (`GO_ONLY=true` cho nhánh beta). `release-go.yml` đẩy `ghcr.io/boystyle2010/appmanager-pro:beta` và `:go`, không đụng `:latest`. armv7 không biên dịch được vì `int` 32-bit (`1<<62` trong QR, `1<<40` khi đọc số) — sửa bằng `math.MaxInt` / `int64`, không hạ Go. govulncheck: không có lỗ hổng. 5.2 chưa chạy (máy build không có dockerd; CI Docker vẫn khởi động bản Python). 5.3: tag `beta` là kênh bản đang chạy `:latest` đã biết; dùng ≥ 1 tuần trên CasaOS là việc của chủ repo.
- **Kênh beta bị ẩn + size (2026-12-20):** image beta đầu tiên gắn `org.opencontainers.image.version=0.35.13`, bằng `:latest`, nên bộ lọc kênh bỏ qua (phiên bản không cao hơn bản ổn định). Lần build sau lấy patch+1 rồi thêm `-beta.1` (0.35.13 → `0.35.14-beta.1`) cho cả nhãn và binary. Docker Hub chưa có tag `beta` (GHCR thì có) — cùng một lần build đẩy cả `ghcr.io` và `docker.io` nếu có secret Hub. Kích thước nén amd64: latest Python 97.4 MB, beta Go 35.5 MB (alpine 3.9, docker 11.3, compose 11.9, binary 7.3). Image Go chỉ copy template, static và `docker_client.py`, không copy cả cây Python. `digitsInt64` kẹp trước khi nhân để chuỗi số dài không bọc vòng int64.
- **About + changelog beta (2026-12-20):** trang Giới thiệu có khối Phần mềm (phiên bản, bản dựng, ngày dựng, image, Go/Python runtime) và Máy chủ (tên máy, nền tảng, kernel, CPU, Docker, IP LAN, uptime) qua `GET /api/about` (không đưa vào OpenAPI). Changelog kênh beta do `auto_update.py beta-notes` đọc đúng thư viện đang ghim (Go, Alpine, Docker CLI, module Go, giao diện) rồi đăng GitHub Release dạng prerelease `v0.35.14-beta.1`, có Component & Version Matrix, Package Integrity và What's Changed. `:latest` không đụng.
- **5.2 / 5.3 trên beta, chưa merge main (2026-12-20):** 24 chuỗi About dịch đủ de/es/fr/ja/zh (coverage 100%). CI nhánh beta: job Docker scenarios build binary Go và đặt `AMP_IMPL=go` (`tests/docker/amp.py`, HTTPS qua `-tls-cert`/`-tls-key`). Job `Go black-box` chạy các bộ HTTP `tests/parity` không cần lab Docker. Bộ gọi thẳng `app.core` (t_run, compose, …) vẫn Python. 5.3: kênh `:beta` đã phát hành và cao hơn `:latest`; dùng ≥ 1 tuần trên CasaOS là việc của chủ repo.
- **Token + bí mật trong lỗi gửi (2026-12-26, sửa cả Python và Go):** `/api/notify*` và `/api/audit` chỉ cho Token quyền full (`fullOnly` = `_FULL_ONLY`). Che thêm Webhook `url`, ntfy `topic`, Signal `number` / `recipients`, Apprise `key`. Câu lỗi gửi qua `internal/redact` (= `app/core/redact.py`) trước khi cắt và lưu. Test: `tests/docker/t_token_secrets.py` (cả 2 bản), `go test ./internal/redact`.
- 2026-12-27: FIX-42 … FIX-50 (đợt 2 của đợt rà soát bảo mật), sửa cùng lúc bản Python (`main`) và Go. Test: `tests/docker/t_compose_safety.py` (Python) + go test từng gói. Chưa chạy trên Docker thật ngoài CI.
- 2026-12-27: FIX-51 … FIX-58 (vòng hai của đợt 2), hai bản cùng lúc; FIX-56, FIX-57 chỉ có ở bản Go. Test như trên + `yamlx_test.go`, `compose_run_test.go`. Bộ Docker thật trong CI chạy mã Python nên không chứng minh gì cho bản Go.
- 2026-12-28: FIX-59 … FIX-63 (vòng ba của đợt 2). Go test: `pending_test.go`, `provenance_test.go`, `update_fix_test.go`, `compose_files_test.go`, `backup_test.go`, `writefile_test.go`, `lint_test.go`.
- 2026-12-28: thêm (cả hai bản) chẩn đoán để báo lỗi, kiểm tra file `.ampbak`, giới hạn mật khẩu file, nhắc xuất 30 ngày (chỉ khi `secrets_sealed`). Test `t_config_check.py` chạy cả Python lẫn Go. Sửa lỗi JS `version is not defined` ở trang Giới thiệu.
