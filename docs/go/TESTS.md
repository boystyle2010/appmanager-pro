# Kịch bản test khi chuyển AppManager sang Go — mọi trường hợp

Đi kèm `docs/go/PLAN.md`. Mỗi kịch bản có **mã** (vd `A-login-03`) để ghi tiến độ / báo lỗi. Cột "Có sẵn" = bộ test hiện có
trong `tests/docker/README.md` đã kiểm tra hành vi này trên bản Python (dùng làm nguồn chi tiết); "MỚI" = phải viết thêm.

## 1. Cách test (quy tắc chung)

### 1.1 Các lớp test
| Lớp | Ở đâu | Chạy khi | Ghi chú |
|---|---|---|---|
| **U** — unit Go | `go/internal/**/_test.go` | mỗi push (`go test ./...`) | véc-tơ chuẩn (RFC), bảng đầu vào → đầu ra lấy từ bản Python |
| **P** — hộp đen HTTP (parity) | `tests/parity/` (Python + httpx) | mỗi push nhánh `go` | chỉ nói chuyện qua HTTP / WebSocket với `AMP_URL`; **không import `app.core`** → cùng một test chạy cho bản Python và bản Go |
| **D** — Docker thật | `tests/parity/` cần dockerd (xem `tests/docker/README.md` mục 1) | trước khi xong mỗi bước đợt 2–4 | registry :5000 / privreg :5001, ntfy, Gotify, Mailpit, Apprise, Keycloak như hiện có |
| **E** — giao diện | `e2e*.js` hiện có (Playwright 390×844) | đợt 5 + khi đụng template | chạy lại NGUYÊN các file e2e cũ với bản Go: phải qua không sửa test |
| **X** — chéo phiên bản | `tests/parity/cross/` | đợt 1, 3.5, 3.6, 4.6, 5 | Python ↔ Go dùng chung `<data>` / gọi nhau |
| **M** — gài lỗi thử | tay, ghi vào `PLAN.md` Tiến độ | phần quyền, phiên, mã hoá, rollback | sửa sai 1 dòng → ít nhất 1 test phải ĐỎ |

### 1.2 Khung `tests/parity/`
- `conftest`-kiểu tự viết (không cần pytest nếu muốn giống `t_*.py`): `AMP_URL`, `AMP_DATA` (thư mục dữ liệu của máy đang test),
  `AMP_IMPL=python|go`, hàm `login(user, pw)`, `token(scope)`, `ws(path)`, `fixture(name)` (chép dữ liệu mẫu vào `<data>` trước khi chạy máy chủ).
- Khởi động máy chủ: Python `uvicorn app.main:app`, Go `go/amp` — cùng env, cổng riêng mỗi bộ.
- **Golden**: `tests/parity/golden/<route>.<fixture>.json` ghi từ bản Python (bước 0.4). So sánh: bỏ trường thời gian / ID ngẫu nhiên
  theo danh sách `VOLATILE` trong khung; thứ tự khoá JSON không quan trọng, thứ tự phần tử danh sách CÓ quan trọng.
- **Dữ liệu mẫu** (`tests/parity/fixtures/`): `empty` (máy mới), `basic` (1 Quản trị, vài app, lịch sử), `full` (3 vai trò, 2FA, Token 3 quyền,
  17 kênh, SSO, máy phụ, quy tắc app, kết quả quét lỗ hổng, Web Push), `legacy-0.16` (DB cũ trước khi có `role` / `session_ver`, để test migration).
- Đồng hồ giả: env `AMP_TEST=1` + `AMP_FAKE_NOW` (cả Python và Go phải hỗ trợ; Python thêm ở bước 0.3, chỉ dùng trong test).
- Mỗi kịch bản in `ok   <mã> <mô tả>` / `FAIL <mã> …`, cuối in `SUMMARY n/m` như bộ hiện có.

### 1.3 Định nghĩa "qua"
Cùng mã HTTP, cùng JSON (trừ `VOLATILE`), cùng tác dụng phụ (DB / file / container / audit / thông báo), cùng nội dung WebSocket
(trừ thời gian). Sai khác có chủ đích → ghi vào `tests/parity/ALLOWED_DIFF.md` kèm lý do, chủ repo duyệt. **Lỗi của bản Python sửa luôn khi chuyển**
(`PLAN.md` mục 7): test viết theo hành vi ĐÚNG, ô đó gắn `py_bug=FIX-nn` (bản Python được phép đỏ ở ô đó), sai khác ghi vào ALLOWED_DIFF với mã FIX.

---

## 2. Kịch bản

### H — Máy chủ, trang, file tĩnh
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| H-page-01 | `GET /` chưa đăng nhập | 302 → `/login` (giữ query `embed…`) | 41, 48 |
| H-page-02 | `GET /` đã đăng nhập | 200, HTML có `amp-build`, `Cache-Control: no-cache`, cookie `amp_theme` → `apple-mobile-web-app-status-bar-style` black / default | 29 |
| H-page-03 | `GET /login` khi chưa có tài khoản / đã có | `is_setup` đúng (tab Tạo tài khoản có chấm vàng) | 41, 43 |
| H-page-04 | `/docs` chưa đăng nhập / đăng nhập / Token | trang tài liệu render server, không CDN | 17 |
| H-page-05 | `/openapi.json` chưa đăng nhập → 401; đăng nhập / Token → JSON có mọi route công khai | | 17 |
| H-page-06 | `/sw.js` (scope `/`, `Service-Worker-Allowed`), `/manifest.json` (`id`, `scope`), `?icon=<tên>` hợp lệ / lạ | | 39, 42 |
| H-static-01 | file tĩnh `?v=<BUILD_ID>` → lưu đệm dài; không `?v` → no-cache; file không có → 404; `../` → 404 | | 29 |
| H-static-02 | `BUILD_ID` đổi khi JS/CSS/template đổi; `/api/apps` trả `build` | | 29 |
| H-sec-01 | header bảo mật: `X-Frame-Options` (trừ `EMBED_ORIGINS`), CSP `frame-ancestors`, `X-Content-Type-Options`, `Referrer-Policy` | giống bản Python từng header | MỚI |
| H-sec-02 | Mọi POST/PUT/PATCH/DELETE `/api/*` với Origin lạ → 403; không Origin + cookie → theo `origin_allowed`; Token (không cookie) → không cần Origin | | 17 |
| H-sec-03 | WebSocket Origin lạ → đóng | | 32 |
| H-embed-01 | `?embed=homeos&theme&accent&lang` qua trang đăng nhập rồi về `/` | query giữ nguyên | 48 |
| H-err-01 | JSON body hỏng / thiếu trường / sai kiểu | 422 cùng dạng `detail` như FastAPI (hoặc ghi ALLOWED_DIFF nếu chỉ khác chữ) | MỚI |
| H-err-02 | route không có → 404 JSON (`/api/…`) / HTML (trang) | | MỚI |
| H-err-03 | phương thức sai (GET vào route POST) → 405 | | MỚI |
| H-env-01 | `APP_DATA_DIR` không ghi được / không tồn tại | tạo được thì tạo, không thì thoát với lỗi rõ | MỚI |
| H-env-02 | `TZ` khác nhau → giờ trong lịch sử / lịch chạy đúng giờ địa phương | | MỚI |
| H-boot-01 | khởi động khi DB đang bị khoá / có `-wal` dở | mở được, không mất dữ liệu | MỚI |
| H-boot-02 | khởi động đọc `self-update-result.json` → ghi Lịch sử 1 lần, đổi tên file | | 6 |
| H-boot-03 | tắt bằng SIGTERM giữa lúc có việc nền | dừng gọn ≤ 10 s, khởi động lại phục hồi (xem U-rec-*) | 9 |

### A — Đăng nhập, phiên, 2FA, khoá IP
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| A-setup-01 | máy mới: `POST /api/auth/setup` tạo Quản trị | 200, có cookie, vai trò admin | 43 |
| A-setup-02 | 12 yêu cầu setup cùng lúc | đúng 1 thành công | 43 |
| A-setup-03 | setup khi đã có tài khoản (kể cả đã đăng nhập) | 400 `Admin already configured` (bản Python trả 400, không phải 403) | 43 |
| A-setup-04 | `RESET_AUTH=true` → mở lại setup đúng 1 lần, dữ liệu khác giữ | | 43 |
| A-setup-05 | tên / mật khẩu không hợp lệ ở setup | 400 cùng thông báo | MỚI |
| A-login-01 | đúng mật khẩu, `remember` false / true | cookie `max_age` ngắn / dài, `httponly`, `samesite=lax`, `secure` khi `X-Forwarded-Proto: https` từ proxy tin cậy | 17 |
| A-login-02 | sai mật khẩu 1–4 lần → 401; lần 5 → khoá IP 15 phút (429 + giây còn lại) | | 17 |
| A-login-03 | khoá IP còn sau khi khởi động lại máy chủ (bền vững) | | MỚI |
| A-login-04 | `X-Forwarded-For` từ IP KHÔNG thuộc `TRUSTED_PROXIES` → bỏ qua; từ proxy tin cậy → dùng IP client | | MỚI |
| A-login-05 | tên đăng nhập khác hoa thường | đăng nhập được | 32 |
| A-login-06 | tài khoản bị khoá / tài khoản SSO đăng nhập bằng mật khẩu | 403 / từ chối, ghi audit | 32, 34 |
| A-login-07 | chưa có tài khoản mà bấm Đăng nhập | báo "chưa có tài khoản" | 41 |
| A-pw-01 | mã băm Argon2 do bản **Python** tạo → bản Go đăng nhập được | | X, MỚI |
| A-pw-02 | mã băm do Go tạo → bản Python đăng nhập được | | X, MỚI |
| A-pw-03 | mã băm tham số cũ (nếu có `needs_rehash`) → băm lại sau đăng nhập | giống bản Python | MỚI |
| A-sess-01 | cookie do Python cấp → Go nhận (và ngược lại) | | X, MỚI |
| A-sess-02 | cookie sửa 1 ký tự / sai salt / hết hạn / `v` cũ | 401 | MỚI |
| A-sess-03 | `session_secret` đổi → mọi phiên hết hạn | | MỚI |
| A-sess-04 | đăng xuất xoá cookie; cookie cũ vẫn hợp lệ về chữ ký (giống Python: phiên không lưu máy chủ) — ghi lại đúng hành vi | | MỚI |
| A-2fa-01 | setup → enable bằng mã đúng; mã sai → 400 | | 17, 37 |
| A-2fa-02 | đăng nhập có 2FA: thiếu mã → yêu cầu mã; mã đúng; mã cũ cùng bước (dùng lại) → từ chối; lệch ±1 bước → nhận | | 37 |
| A-2fa-03 | mã dự phòng: dùng được 1 lần, số còn lại giảm, tạo bộ mới làm bộ cũ hết hiệu lực | | MỚI |
| A-2fa-04 | tắt 2FA cần mật khẩu / mã | | MỚI |
| A-2fa-05 | QR SVG + `otpauth://` URI đúng issuer / tên | | MỚI |
| A-pw-04 | đổi mật khẩu: sai mật khẩu cũ → 400; đúng → thiết bị khác đăng xuất, thiết bị này còn | | 32 |
| A-me-01 | `/api/auth/me`, `/api/auth/security` mọi vai trò / tài khoản SSO | | 32, 36 |
| A-2fa-06 | tài khoản SSO không bật 2FA ở AppManager | 400 (FIX-07) | MỚI |
| A-pw-05 | sai mật khẩu cũ 5 lần ở đổi mật khẩu → khoá IP (cả đăng nhập) | 429 (FIX-08) | MỚI |

### R — Vai trò và quyền (chạy TỰ ĐỘNG trên MỌI route)
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| R-matrix-01 | Bảng **mọi route × {chưa đăng nhập, viewer, operator, admin, Token read, Token update, Token full}** (Token hết hạn / sai IP: R-tok-04/05) sinh tự động từ `/openapi.json` + danh sách WS | mã trạng thái (200/4xx) giống hệt bản Python ở MỌI ô (không cần thân trả lời) | 17, 32, MỚI (toàn bảng) |
| R-matrix-02 | như trên cho WebSocket (`/ws/logs/x`, `/ws/task-manager`, `/ws/update/x`, `/ws/update-all`, `/ws/deploy`) | đóng 4401 / 4403 giống bản Python | 32 |
| R-role-01 | đổi vai trò / khoá / đặt lại mật khẩu → phiên người đó hết ngay (401 ở request kế), người khác không ảnh hưởng | | 32 |
| R-role-02 | luôn ≥ 1 Quản trị đang hoạt động: hạ / khoá / xoá Quản trị cuối → 400 | | 32 |
| R-user-01 | thêm tài khoản: trùng tên (mọi kiểu chữ), tên sai regex, `token:` đầu, mật khẩu ngắn, vai trò lạ, quá 50 tài khoản | 400 | 32 |
| R-user-02 | xoá tài khoản, sửa email / vai trò, `last_login`, `last_ip`, `created_by` | | 32 |
| R-user-03 | xoá tài khoản rồi tạo lại cùng tên → cookie cũ KHÔNG dùng được | 401 (FIX-09) | MỚI |
| R-audit-01 | mọi hành động quan trọng ghi audit đúng `user`, `action`, `detail`, IP; `/api/audit?user=` lọc đúng | so danh sách action Python ↔ Go sau cùng một kịch bản | 17, 32, MỚI |
| R-tok-01 | tạo Token (trả thô 1 lần, lưu SHA-256), quá 25 → 400, hạn dùng, giới hạn IP / CIDR, xoá | | 17 |
| R-tok-02 | Token sai → tính vào khoá IP như đăng nhập sai | | 17 |
| R-tok-03 | Token full không đụng được `_NEVER` (auth, tokens, registry-logins, servers, users, sso, config, homeos-link) | 403 | 17, 32 |
| R-health-01 | `/api/health` không Token → chỉ `status`; có Token → chi tiết | | 17 |
| R-tok-04 | Token giới hạn IP: mạng / IP đơn được phép → 200, IP khác → 403 "not allowed from {ip}"; IP viết kiểu khác (bit host, netmask, zone, IPv4-mapped) chuẩn hoá như `ipaddress` của Python | | MỚI (`t_r_tokens.py`) |
| R-tok-05 | Token hết hạn → 401 "This API token has expired" + `WWW-Authenticate: Bearer`, danh sách có `expired: true` | | MỚI |
| R-tok-06 | Token lạ / không `amp_` / quá 100 ký tự → 401; `Authorization: Basic` bị bỏ qua; Token sai + phiên đúng → 401 (Token được xét trước) | | MỚI |
| R-tok-07 | 5 Token sai → IP bị khoá (429 + `Retry-After`, chặn cả đăng nhập mật khẩu); 403 (thiếu quyền) KHÔNG tính | | MỚI |
| R-tok-08 | `days` đọc như Pydantic (`"7"`, `2.0`, `true` được; `1.5` / `"abc"` / `[1]` / `null` → 422 đúng `type`) | | MỚI |
| X-tok-01 | Token tạo ở bản này dùng ở bản kia (cả 2 chiều), giới hạn IP giữ nguyên, `/api/tokens` giống từng byte, ghi `last_used` không đổi trường khác | | MỚI (`cross/x_docs.py`) |
| X-docs-01 | `/openapi.json` + `/docs` (EN / VI / `embed` / `X-Forwarded-Proto` tin / không tin theo `FORWARDED_ALLOW_IPS`) GIỐNG HỆT từng byte giữa 2 bản | ảnh chụp lược đồ cũ → báo | MỚI |

### S — SSO / OIDC, liên kết Home OS
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| S-oidc-01…34 | toàn bộ 34 trường hợp bộ 34 (PKCE, Basic / post, state giả, aud / azp / exp / iat / nonce sai, chữ ký sai, `alg=none`, ES256 qua HTTP bị từ chối / HTTPS nhận, issuer khác, chứng chỉ tự ký, sai secret, trùng tên tài khoản mật khẩu (`link_existing`), tắt tự tạo, trùng tên khác sub, tên có dấu, nhóm chỉ trong userinfo, userinfo của người khác bị bỏ, tài khoản bị khoá, quyền xem cấu hình) | giống bản Python | 34 |
| S-oidc-35 | Keycloak 26 thật (form, RS256, nhóm → vai trò, scope `groups` tự bỏ) | | 35 |
| S-oidc-36 | JWKS đổi khoá (kid mới) → tải lại 1 lần, kid lạ lần 2 → từ chối | | MỚI |
| S-oidc-37 | RS384 / RS512 / PS256 (nếu Python nhận) / ES384 | giống bản Python | MỚI |
| S-oidc-38 | cookie `amp_oidc` hết hạn 10 phút / sửa | từ chối, KHÔNG tính khoá IP, có audit | 34 |
| S-oidc-39 | đồng bộ vai trò mỗi lần đăng nhập, không hạ Quản trị cuối | | 34 |
| S-hos-01…20 | toàn bộ bộ 48 (mã `hos_…` chỉ trả 1 lần, vé đúng / dùng lại / hết hạn / lệch giờ 30 s / quá dài / sai `iss` / sai chữ ký (tính khoá IP), `next` an toàn, tài khoản bị khoá, tắt tính năng, mã mới huỷ mã cũ, sao lưu cấu hình phần SSO) | | 48 |
| S-hos-21 | vé do Home OS THẬT ký (`GET /api/appmanager/sso` của home-os) → bản Go nhận | | X, MỚI |

Đã có (bước 3.4): `tests/parity/t_o_sso.py` (O-sso-01…29, O-hos-01…12; nhà cung cấp OIDC giả `ssofix.py` trên
https://sso.test qua fakenet), `cross/x_sso.py` (X-sso-01…06, X-hos-01…03), `go test ./internal/oidc` + `./internal/homeos`
(so từng hàm với Python thật qua `pyref`). Các ô FIX-15 (dữ liệu nhà cung cấp sai kiểu → Python 500) chỉ ở test đơn vị.
Còn thiếu: S-oidc-35 (Keycloak thật), S-hos-21 (Home OS thật), ES256 qua HTTP ở hộp đen (proxy giả chỉ HTTPS).

### N — Thông báo, Web Push
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| N-ch-01…17 | Mỗi kênh trong `CHANNEL_TYPES` (telegram, discord, slack, teams, googlechat, mattermost, matrix, signal, ntfy, gotify, bark, pushover, pushbullet, email, apprise, webhook, webpush): Gửi thử → request ra ngoài **giống từng byte** bản Python (URL, header, JSON / form, trừ thời gian) — bắt bằng máy chủ giả ghi lại request | | 15, 21, MỚI (so byte) — ĐÃ CÓ 15 kênh HTTP (`t_n_notify.py` N-ch-01…16 gửi thật qua fakenet; byte so Python ở `go test ./internal/notify` TestBuildMatchesPython); Email / Web Push — ĐÃ CÓ ở 3.3 (`t_n_webpush.py`) |
| N-ch-18 | thiếu trường `REQUIRED` → 400; `SECRET_FIELDS` không bao giờ trả về trình duyệt (GET hiện `***` / `has_…` như cũ); sửa kênh để trống bí mật = giữ bí mật cũ | | 15, MỚI — ĐÃ CÓ (`t_n_notify.py` N-ch-18a…d, `cross/x_notify.py`) |
| N-enc-01 | Bark AES-128/192/256-CBC, Webhook AES-256-GCM: giải mã bằng thư viện `cryptography` ra đúng nội dung; khoá / IV sai độ dài → 400 | | 23 — ĐÃ CÓ (giải mã bằng `app/core/aes.py` thuần Python — sandbox không có `cryptography`) |
| N-enc-02 | Webhook HMAC chữ ký đúng | | 15 — ĐÃ CÓ |
| N-priv-01 | chế độ riêng tư mọi kênh: không lộ tên app / phiên bản | | 23 — ĐÃ CÓ (Webhook; mọi kênh ở TestBuildMatchesPython) |
| N-ev-01 | 9 sự kiện (`EVENTS`) bật / tắt từng kênh; `CRITICAL` vượt giờ im lặng; sự kiện thường trong giờ im lặng → gom `digest` khi hết giờ (`notify_deferred`) | | 15 — ĐÃ CÓ (TestEventSourcesMatchPython: giờ im lặng / gom digest / critical) |
| N-ev-02 | `notify_known_events`: sự kiện mới tự bật cho kênh cũ đúng 1 lần | | 30 — ĐÃ CÓ (`t_n_notify.py` N-ev-02, `x_notify.py` X-old-*) |
| N-ev-03 | `update_available` không báo lặp cùng phiên bản (`notify_seen_updates`), báo lại khi bản mới đổi | | 15 — ĐÃ CÓ (TestEventSourcesMatchPython) |
| N-ev-04 | app crash-loop → `app_unhealthy` 1 lần + `app_recovered`; ổ đĩa ≥ `notify_disk_pct` → `disk_low` 1 lần / mức | | 15 — ĐÃ CÓ logic (container giả, so Python); Docker thật chưa |
| N-lang-01 | `notify_lang` en / vi / ja / de / mã lạ → en; chỗ trống `{app}` `{n}` | | 46 — ĐÃ CÓ en / vi / ja / de / mã lạ (`t_n_notify.py`, `x_notify.py`) |
| N-native-01 | kiểu điện thoại (webpush / bark): không emoji / "•", tiêu đề gọn, "+N more", `badge`, `url=/?filter=updates` | | 39 — ĐÃ CÓ (Bark + Web Push ở TestBuildMatchesPython) |
| N-wp-01 | véc-tơ RFC 8291 + RFC 6979 (U); ECDH / ECDSA đối chiếu `cryptography`; điểm ngoài đường cong bị từ chối | | 39 — ĐÃ CÓ (`go test ./internal/webpush`: TestStandardVectors, TestCryptoMatchesPython so `ec256` / `webpush.encrypt` / `vapid_headers` của Python từng byte; Go dùng `crypto/ecdh`) |
| N-wp-02 | khoá VAPID cũ từ DB Python dùng tiếp (thiết bị không cần đăng ký lại) | | X, MỚI — ĐÃ CÓ (`cross/x_webpush.py`: khoá Python → Go và Go → Python, thiết bị đăng ký ở Python nhận tin do Go gửi) |
| N-wp-03 | đăng ký (tối đa 50, cùng endpoint thì thay), kênh "Web Push" tự tạo lần đầu, 404/410 → tự xoá, xoá, Gửi thử, Chỉ xem 403 | | 39 — ĐÃ CÓ (`t_n_webpush.py` N-wp-01…18: dịch vụ push giả trên đúng tên miền, giải mã + kiểm chữ ký VAPID, Urgency theo sự kiện; Chỉ xem 403 ở `t_r_matrix.py`) |
| N-mail-01 | Email starttls / ssl / none qua Mailpit thật; sai mật khẩu → lỗi rõ, không treo luồng chính | | 21 — ĐÃ CÓ với máy chủ SMTP giả (`smtpfix.py`, `t_n_webpush.py` N-mail-01…15: none / STARTTLS / SSL có kiểm chứng chỉ, CRAM-MD5 → PLAIN → LOGIN như smtplib, câu lỗi, người nhận bị từ chối, chặn chèn header); Mailpit thật: chưa |

### G — Registry, kiểm tra bản mới, kênh phát hành
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| G-dig-01 | HEAD trước GET (không tốn quota Docker Hub); digest đa kiến trúc khớp đúng kiến trúc máy | | 13 |
| G-dig-02 | Docker Hub, GHCR, registry riêng (:5000), registry có mật khẩu (:5001 qua `registry_logins` → `docker-config`) | | 14 |
| G-dig-03 | image ghim digest (`@sha256`) → không báo cập nhật | | 5 |
| G-dig-04 | image local không có registry / tag `latest` đã bị xoá trên registry | báo đúng như Python | MỚI |
| G-net-01 | 429 / hết lượt → tạm dừng nguồn (`net_blocks`), hiện ở `/api/system/api-status`, `resume` mở lại; cache SQLite; 503 không xoá kênh đã biết | | 13, 25 |
| G-ver-01 | so phiên bản: semver, `v1.2.3`, `1.2.3-ls45`, ngày (`2024.12.01`), số build, nhãn OCI `org.opencontainers.image.version`, image hệ điều hành (ubuntu `24.04`) | bảng 100+ cặp lấy từ bản Python (U) | MỚI (U) |
| G-chan-01 | kênh beta / dev / ổn định, biến thể `latest` ↔ `latest-full`, cảnh báo đổi biến thể | | 25, 28 |
| G-log-01 | changelog GitHub release (có / không token GitHub), lọc dòng checksum, Markdown | | MỚI |
| G-api-01 | `/api/updates/check`, `/api/apps/{n}/check`, `/versions`, `/channel-preview`, `/image-tags` | golden JSON | 24 |

### U — Cập nhật app (rủi ro cao nhất)
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| U-comp-01 | app compose thường: pull → recreate → healthy → Lịch sử success, image cũ dọn theo `prune_old_images` | | 2, 26 |
| U-comp-02 | app CasaOS (`CASAOS_APPS_DIR`), trùng tên container giữa project | | 2 |
| U-comp-03 | image mới không chạy → **tầng 1**: trả compose chạy tốt + image cũ, giữ dữ liệu → Lịch sử `rolled_back` | | 2, 6 |
| U-comp-04 | tầng 1 vẫn hỏng → **tầng 2**: khôi phục file cài đặt từ bản sao lưu (log giữ nguyên) | | 2 |
| U-comp-05 | compose bị sửa sau lúc tạo container → rollback về bản chạy tốt, không phải file hiện tại | | 2 |
| U-comp-06 | `auto_rollback=false` → để nguyên, báo lỗi | | MỚI |
| U-comp-07 | `backup_before_update` bật / tắt; giới hạn `backup_max_mb`, `backup_file_max_mb`, `backup_keep` | | 2 |
| U-hc-01 | healthcheck `starting` → chờ tới `hc_limit` (start_period + (retries+1)×interval + 5, ≤ 120 s); vẫn starting nhưng chạy → đạt; unhealthy → rollback | | 51 |
| U-hc-02 | không healthcheck → chờ `health_wait_seconds`, restart-loop → hỏng | | 2 |
| U-run-01…33 | toàn bộ bộ 1 docker run (mạng / IP tĩnh / alias / volume ẩn danh / sidecar `--network container:` / `--link` / env / nhãn / cap / device / ulimit / log driver / restart policy / `<tên>-amp-old` giữ tới khi bản mới khoẻ, hỏng trả lại) | `docker inspect` trước / sau giống nhau mọi trường trừ Image / Id / Created | 1, MỚI (so inspect tự động) |
| U-run-34 | `--rm` → chỉ xem, không cập nhật | | 5 |
| U-run-35 | Swarm / K8s / Unraid / Synology (`manage_kind` external) → không cập nhật | | 5 |
| U-lock-01 | 2 cập nhật cùng app cùng lúc → 1 chạy, 1 bị từ chối (409); cập nhật + lưu compose cùng lúc | | 5, 51 |
| U-lock-02 | app đang dừng → cập nhật xong vẫn dừng (giống Python) | | 5 |
| U-all-01 | update-all: bỏ app trong `update_all_excluded`, tuần tự, app hỏng không chặn app sau, tổng kết | | 26 |
| U-job-01 | `POST /api/apps/{n}/update` → job, `GET /api/jobs/{id}`: `status`, `progress {stage, percent}` (backup → pull → recreate → health → rollback / done), `result.message` / `error`; giữ 50 job | | 17, 50 |
| U-job-02 | chữ log updater giống TỪNG DÒNG bản Python (giao diện `updProg()` đọc) | so log 5 kịch bản: success / same / warn / rolledback / failed | MỚI |
| U-ws-01 | `/ws/update/{n}`, `/ws/update-all`: thứ tự tin nhắn, kết thúc, ngắt giữa chừng không huỷ cập nhật | | 7 |
| U-pol-01…14 | quy tắc tự cập nhật bộ 26 (mức all / minor / patch, đợi N ngày theo `first_seen`, ngày + giờ, chạy bù, 1 lần / ngày, tắt chung) — với đồng hồ giả | | 26 |
| U-pol-15 | bấm tay vẫn cập nhật bỏ qua quy tắc; `auto_hold.code` trên `/api/apps` | | 27 |
| U-rec-01…08 | kill tiến trình giữa lúc cập nhật + khởi động lại dockerd → phục hồi lúc khởi động (`recover_interrupted_sync`) | | 9 |
| U-big-01 | 120 container, tên dài, Postgres thật, app khởi động chậm, macvlan | | 11 |

### C — Compose: sửa, lưu, deploy, gỡ, chuyển đổi
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| C-yaml-01 | đọc / ghi compose giữ: chú thích, dòng trống, thứ tự khoá, kiểu ngoặc, anchor / alias `<<: *`, chuỗi nhiều dòng `|` `>`, `${VAR}` | so file sau khi sửa 1 trường: chỉ dòng đó đổi | MỚI (quan trọng: ruamel → yaml.v3) |
| C-yaml-02 | `to-yaml` / `to-ui` khứ hồi không đổi file | | 4 |
| C-lint-01…25 | toàn bộ bộ 49 (gõ sai khoá / giá trị, gợi ý "Sửa thành", cổng sai, thiếu image, lỗi YAML thụt lề / Tab / khoá trùng / ngoặc, `${VAR}` bỏ qua, lỗi `docker compose config` gắn dòng) | JSON `{line,col,len,sev,code,params,fix}` giống hệt | 49 |
| C-apply-01…24 | toàn bộ bộ 51 (không đổi → xong ngay; đổi → 10 s + theo dõi 120 s; sập muộn → trả compose cũ `rolled_back`; sập ngay; healthcheck chậm / hỏng; lưu lần 2 huỷ theo dõi cũ; bị tạo lại bởi việc khác → thôi) + `apply-status` từng phase | | 51 |
| C-dep-01 | deploy app mới (`/api/deploy/generate`, `/validate`, `/ws/deploy`), compose sai → `problems` | | 7 |
| C-dup-01 | `compose/duplicates`, `compose/rollback` | | MỚI |
| C-un-01…10 | gỡ app (+ AppData, + image dùng chung không xoá), `uninstall-check`, chặn gỡ thư mục chứa compose của AppManager | | 12, 16 |
| C-conv-01 | docker run → compose (`compose-convert` GET / POST): đổi tên container cũ + dừng, `up`, lỗi → trả lại | | MỚI |
| C-run-01 | `run-command`: lệnh `docker run` tương đương (so chuỗi với Python cho 20 container mẫu) | | 4, MỚI |
| C-edit-01…20 | Edit Config docker run (YAML ↔ cấu hình, `body_from_yaml`) bộ 4 | | 4 |

### B — Sao lưu / khôi phục cài đặt app, sao lưu cấu hình AppManager
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| B-app-01 | chọn file: json/yaml/toml/ini/conf/env/xml, db nhỏ + -wal/-shm, chứng chỉ, file không đuôi ≤ 1 MB; bỏ media/storage/share/downloads/sync/cache/backups, file > 50 MB | danh sách file trong bản sao lưu GIỐNG HỆT Python trên cây thư mục mẫu 500 file | 2, MỚI (so danh sách) |
| B-app-02 | khôi phục chỉ thay đúng các file đó, log giữ, kèm compose + image; image cũ đã xoá → tải lại theo digest | | 2, 3 |
| B-app-03 | bản sao lưu do Python tạo → Go khôi phục được (và ngược lại) | | X, MỚI |
| B-app-04 | `/api/backups`, `restore`, `delete`, tên file lạ / `../` → từ chối | | 30 |
| B-cfg-01…27 | toàn bộ bộ 37 (`.ampbak`: mật khẩu ngắn, sai mật khẩu, sửa đầu / dữ liệu, định dạng mới hơn, khôi phục một phần, sang máy mới đăng nhập + 2FA + Token, bản tự lưu trước khi khôi phục (giữ 5), file không có Quản trị, quyền) | | 37 |
| B-cfg-28 | `.ampbak` do Python tạo → Go mở / khôi phục; Go tạo → Python mở | | X, MỚI |
| B-cfg-29 | mọi khoá trong `SETTING_SECTIONS` có mặt; khoá mới thêm ở Go cũng phải có | | MỚI |

Đã có (bước 3.5): `tests/parity/t_b_config.py` (B-cfg-01…22), `cross/x_config.py` (X-cfg-01…05 = B-cfg-28),
`go test ./internal/cfgbak` (so `decrypt` / `encrypt` / `summary` với Python thật).

### M — Nhiều máy chủ
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| M-srv-01…26 | toàn bộ bộ 19 (HTTP / HTTPS tự ký, Token sai / chỉ đọc / bị xoá → 424, máy bản cũ / chuyển hướng / chết, cập nhật + start/stop/restart thật từ xa, audit 2 máy, không trả Token về trình duyệt) | | 19 |
| M-srv-27…59 | bộ 30 phần máy phụ (log / tải log luồng, danh sách sao lưu, khôi phục từ xa, `watch_once` 2 lần lỗi mới báo, nhớ qua khởi động lại, báo kết nối lại + thời gian mất) | | 30 |
| M-x-01 | máy chính **Go** ↔ máy phụ **Python 0.34** và máy chính **Python** ↔ máy phụ **Go** | mọi thao tác như trên | X, MỚI |

Đã có (bước 3.6): `tests/parity/t_m_servers.py` (M-srv-01…42, máy phụ giả trong tiến trình test), `cross/x_servers.py`
(X-srv-01…06 = M-x-01 phần đọc + lỗi; cập nhật thật từ xa chờ 4.4), `go test ./internal/servers ./internal/jobs`
(`watch_once`, `_progress` so với Python thật).

Đã có (bước 3.7): `tests/parity/t_v_vulns.py` (V-vul-01…24 + V-cache-01…04, Trivy giả = image busybox + script trên registry
cục bộ, cần Docker), `cross/x_vulns.py` (X-vul-01…06, không cần Docker), `go test ./internal/vulnscan` (so với Python thật).

Đã có (bước 3.8): `tests/parity/t_d_data.py` (D-lint-01…06, D-prune-01…06, D-data-01…20; cần Docker, tự build image
`ampd-own:test` = python:3.13-alpine + `amp` tĩnh làm container "appmanager-pro" giả), `go test ./internal/compose`
(136 mẫu trong `testdata/lint_cases.json` so với Python thật + `locate_compose_error`), `./internal/datasetup`, `./internal/pyx`
(`get_close_matches`). Chưa có: thêm / đổi mount thành công (chờ 4.6).

Đã có (bước 4.1): `tests/parity/t_b_backup.py` (B-bak-01…22, cần Docker + registry cục bộ: khôi phục file / image /
compose / tải lại theo digest / lỗi / quyền), `go test ./internal/backup` (cây mẫu ~500 file: chọn file + lý do bỏ qua,
kết quả + file mô tả + danh sách mục của `create_backup`, khôi phục chéo bản Python tạo ↔ bản Go tạo, `_safe_members`,
`_split_ref`, `realpath`), `./internal/compose` (`_set_compose_image` so với ruamel), `./internal/snapshot` (đọc / ghi chéo,
`rollback_compose_text`, giờ Docker). B-app-01 / B-app-03 = các test Go này.

### K — Danh sách app (Docker thật, `tests/parity/dockerfix.py`)
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| K-app-01…17 | `/api/apps`: ẩn container phụ / `-amp-old`, CasaOS (tiêu đề en_US, icon, cổng, index, service phụ "(cache)", nguồn GitHub từ icon), compose trùng khác nội dung, compose mất file → `not_mounted` + thư mục nên mount, docker run (cổng, nhãn OCI, AppData), bộ đệm (bản mới / Skip / đã cập nhật / lỗi / kênh hỏng), quy tắc + `auto_hold`, sao lưu, `--rm`, Swarm, nhãn Ubuntu, is_self, sắp xếp, tóm tắt; quy tắc JSON hỏng (FIX-10) | | MỚI (`t_k_apps.py`) |
| K-act-01…10 | start / stop / restart / kill theo tên + id ngắn, hành động lạ 400, container lạ 404, audit, Token update (không được kill) | | MỚI |
| K-bak-01 | `/api/backups` mới nhất trước, bỏ file tên lạ | | MỚI |
| X-app-01…03 | 2 bản cùng lúc, cùng dữ liệu + Docker: `/api/apps`, `/api/backups`, `/api/health` giống từng byte (trừ `uptime`; health khác đúng FIX-11) | | MỚI (`cross/x_apps.py`) |

### N — Kiểm tra bản mới: registry / Docker Hub / GitHub (`tests/parity/fakenet.py` = internet giả)
Proxy HTTPS (CONNECT) trong tiến trình test, CA tự ký (`openssl`), máy chủ chạy với `HTTPS_PROXY` + `SSL_CERT_FILE`:
registry v2 giả (Bearer token ở realm riêng / Basic / không cần đăng nhập, index nhiều kiến trúc, config blob có nhãn,
`tags/list` chia trang), API tag Docker Hub giả, API GitHub giả (release / tags / contents / commits / compare, ETag → 304).
Container thật gắn tag giả (`docker tag`), digest local = digest thật của image mirror. Mọi thao tác chạy Python rồi Go:
so câu trả lời (bỏ giờ / uptime) VÀ danh sách request ra ngoài.
| Mã | Trường hợp | Có sẵn |
|---|---|---|
| N-chk-01…11 | HEAD trùng digest → dừng (không GET), phiên bản thật từ tag cùng digest trên Hub; bản build mới + nhãn OCI; kênh dev / beta bỏ quên; tag ghim → 1.3.0 (không nhảy major, không beta, không biến thể khác); GHCR + changelog bỏ checksum; registry riêng Basic chưa / đã đăng nhập; config digest = image ID → không báo ảo; 429 → tạm dừng + lần sau không gọi; CHANGELOG.md tóm tắt; bản beta → beta mới hơn + ghi chú prerelease | MỚI (`cross/x_registry.py`) |
| N-det / N-cache | `/details` (refresh, 404, 422), lần 2 dùng bộ đệm (tag Hub, token, GitHub ETag) | MỚI |
| N-login / N-stat | `/api/system/registry-logins` sai / thiếu / 422 / đúng → `docker-config/config.json`; xoá; `/api/system/api-status` (không lộ Token), resume | MỚI |
| N-ver / N-img / N-prev | `/versions`, `/api/image-tags` (Hub + `tags/list`, 400 / 422), `/channel-preview` (kênh, phiên bản trong danh sách, tag lạ 400, thiếu 422) | MỚI |
| N-pref | `/prefs`: repo riêng → kiểm tra lại, quy tắc sai 400 / không phải object 422 / mặc định lưu rỗng | MỚI |
| N-all | `/api/updates/check` song song: cùng tập request, `/api/apps` + MỌI cột `update_cache` giống (trừ giờ) | MỚI |
| unit | `go test ./internal/registry`: đọc tag ghim / thử nghiệm / kênh, `_same_line` (36×36), `parse_image_ref`, slug GitHub, `strip_checksums`, `summarize_release_notes`, `_older` — so với Python thật | MỚI |

### L — Log, tài nguyên, hệ thống
Bước 2.4: container mẫu `ampl-*` trên Docker thật (`tests/parity/logfix.py`). Chạy từng bản: `t_l_logs.py`; hai bản cùng lúc
so từng byte: `cross/x_logs.py`.
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| L-log-01…28 | `/logs`: khoá đúng thứ tự, dấu thời gian, `\r` tách dòng (`splitlines`), stdout + stderr, U+FFFD, mức error (ANSI, Traceback + dòng thụt lề, `[E]`, `ſegfault`, không nhận `éerror`) / warn, tìm nhiều từ / `-từ` không phân biệt hoa thường, bỏ ANSI / OSC khi tìm, Σ cuối từ, `limit` < 50 / 0 / lax / rất lớn / sai (422), range all / sai, thứ tự lỗi (range trước level), tên sai / không có / > 255, `q` trả nguyên văn, TTY, 401 trước 422 | như Python | MỚI (`t_l_logs.py`) |
| L-dl-01…06 | `/logs/download`: kiểu + tên file theo phút, dòng đầu, bỏ mã màu, `\r` giữ trong dòng, tìm + mức, nhật ký `logs_download`, 400 / 404 không ghi nhật ký | như Python | MỚI |
| L-his-01…06 | `/api/system/history`: 1 container / tổng theo `ts` (cpu float, mem int), `hours` kẹp 1…168 nhưng trả nguyên văn (cả số rất lớn), 422 | như Python | MỚI |
| L-sto-01…02 | `/api/system/storage`: khoá, số container = `docker ps -a`, tổng = 4 phần, định dạng | như Python | MỚI |
| L-ws-01…14 | `/ws/logs`: 150 dòng cuối + giữ mở, không cookie / Origin lạ → 4401, không Origin (không phải trình duyệt) → được, container không có → "Stream closed" + 1000, container thoát → 1000, TTY UTF-8 (FIX-12); `/ws/task-manager`: khoá / kiểu / ≥ 2 khung, số container chạy / tổng, 4401, vai trò Chỉ xem dùng được; GET thường / POST tới `/ws/…` → 404 | như Python | MỚI |
| X-log / X-dl / X-his / X-sto / X-ws | hai bản cùng lúc: giống hệt từng byte (task-manager: khoá / kiểu / trường cố định) | | MỚI (`cross/x_logs.py`) |
| unit | `go test ./internal/logs`: giải mã UTF-8 "replace" (300 chuỗi byte ngẫu nhiên), `splitlines`, `lower`, `level_of`, `strip_ansi`, `parse_query`, `_Filter` 12 tổ hợp; `./internal/monitor`: 2 bản `format_bytes`, `round(x, 1)` | như Python | MỚI |
| L-log-02b | `/ws/logs` nhiều client cùng lúc, container bị xoá giữa chừng | | 7, 31 |
| L-res-01 | mẫu CPU/RAM 5 phút vào `resource_samples` (lịch — bước 3.1) | | MỚI |
| L-sys-01 | `prune` (images / containers / build cache / volumes), dọn SSD theo lịch (`auto_prune_*`) | | MỚI |
| L-sys-02 | `/api/system/caches` + `clear` (http / updates (giữ phiên bản + `first_seen`) / resources / sso) | | 42 |
| L-hist-01 | `/api/history/{id}/log`, Lịch sử đồng thời không lẫn | | 5 |
| L-set-01 | `GET/POST /api/settings`: mọi khoá, giá trị ngoài giới hạn (vd `check_interval_hours` 0 / 200) bị kẹp như Python, đổi lịch → lịch chạy lại | | ĐÃ CÓ (`t_s_settings.py` S-set-01…10, S-pr-01…06) |
| S-his-01…06 | `/api/settings` có Lịch sử 30 dòng (khoá, `has_log`), `/api/history/{id}/log` (khoá, 404, 422 `path.history_id`, id rất lớn → 404 = FIX-14) | như Python | MỚI (`t_s_settings.py`) |
| S-start-01…04 | Docker thật: kiểm tra lúc khởi động khi bộ đệm trống / cũ > 1 giờ / giờ không múi; bộ đệm mới → không kiểm tra | như Python | MỚI |
| X-set / X-his | hai bản cùng lúc: GET + POST 8 bộ giá trị (cả 422) + log lịch sử (có U+2028) giống hệt từng byte | | MỚI (`cross/x_settings.py`) |
| unit | `go test ./internal/sched`: `CronTrigger` so APScheduler thật (đổi giờ mùa hè / đông), `IntervalTrigger`, 1 phiên bản, bỏ lượt trễ, thay job | | MỚI |

### V — Quét lỗ hổng
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| V-01…29 | toàn bộ bộ 44 (tắt mặc định, 409 khi chưa cài, cài Trivy thật, quét, đếm mức / có bản vá, chi tiết, `vuln_found` chỉ lỗi mới, < 24 giờ bỏ qua trừ `force`, quyền, lịch, sao lưu cấu hình, gỡ Trivy giữ kết quả, chấp nhận / bỏ chấp nhận, khiên trên thẻ) | | 44 |
| V-30 | armv7: tải Trivy từ GitHub + kiểm SHA-256 (cần chủ repo thử trên Pi) | | chưa thử được |

### D — Thiết lập thư mục Data, i18n, Home OS
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| D-data-01…21 | bộ 16 (ẩn docker.sock, nhập tay / tự quét, đổi đường dẫn, gỡ, chặn gỡ thư mục chứa compose của AppManager, mở rộng sang thư mục cha) | | 16 |
| D-i18n-01…16 | bộ 46 (7 ngôn ngữ, file hỏng / một phần, `languages()` → `window.AMP_LANGS` cùng nội dung) | | 46 |
| D-hos-01 | Home OS 0.18 thật gọi bằng Token Cập nhật: `/api/apps`, start/stop/restart, update + job `progress`, check — `internal/appmanager` của home-os chạy không sửa | | X, MỚI |

### SU — AppManager tự cập nhật
| Mã | Trường hợp | Mong đợi | Có sẵn |
|---|---|---|---|
| SU-01…16 | bộ 6 (compose / docker run, `amp:bad` → rollback giữ DB, sửa chính nó) | | 6 |
| SU-17…22 | bộ 10 (mất điện khi tự cập nhật, helper chạy lại, `self-update-progress.json`) | | 10 |
| SU-23 | **Python 0.34 → Go**: helper image cũ (Python) tạo container Go, `/login` OK, DB giữ, Lịch sử ghi | | X, MỚI |
| SU-24 | **Go hỏng → về Python**: image Go cố ý lỗi → helper trả compose + tag Python, DB Python đọc được (Go chưa ghi gì Python không hiểu) | | X, MỚI |
| SU-25 | **Go → Go** bản mới, và Go → Go hỏng | | MỚI |
| SU-26 | nhúng trong Home OS: Giới thiệu → Cập nhật ngay (`homeos:update`) | | chủ repo thử |

### E — Giao diện (chạy lại nguyên file e2e hiện có với bản Go)
`e2e5, 6, 7, 9–26, 28–32` (+ `e2e27_sw_offline` tay). Mọi file phải qua KHÔNG sửa test. Thêm ảnh so sánh Python ↔ Go cho 10 màn hình
chính (danh sách app, cửa sổ cập nhật đang chạy, log, compose, Cài đặt trang đầu + 5 trang con, đăng nhập) — khác pixel > 0,5 % → xem tay.

### PERF — Đo lường (đợt 5)
| Mã | Trường hợp | Mong đợi |
|---|---|---|
| PERF-01 | cỡ image amd64 / arm64 / armv7 | ≥ 50 % nhỏ hơn số đo 0.2 |
| PERF-02 | RAM rảnh với 50 container, RAM lúc update-all | ≥ 50 % thấp hơn |
| PERF-03 | `/api/apps` 120 container (đã có cache) | ≤ bản Python |
| PERF-04 | khởi động tới `/api/health` OK | < 1 s |
| PERF-05 | Trivy image: 0 HIGH/CRITICAL thuộc phần AppManager; govulncheck sạch | |
| PERF-06 | chạy 72 giờ với lịch thật: không rò goroutine / FD / RAM (so `/proc` đầu / cuối) | |

## 3. Thứ tự viết test (khớp các bước trong PLAN.md)
0.3 khung + H + A + R (bảng tự động) → 0.4 golden → mỗi bước đợt 1–4 viết nhóm tương ứng TRƯỚC khi viết code Go:
1.x → H, A, R; 2.x → G, L; 3.1 → U-pol; 3.2–3.3 → N; 3.4 → S; 3.5 → B-cfg; 3.6 → M; 3.7 → V, L-sys; 3.8 → D, C-lint;
4.1 → B-app; 4.2–4.4 → U; 4.5 → C; 4.6 → SU; 5 → E, PERF, X toàn bộ.
