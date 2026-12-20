# Sai khác được phép giữa bản Python và bản Go

Mỗi dòng ứng với một `FIX-nn` trong `docs/go/PLAN.md` mục 7. Test hộp đen gắn `py_bug="FIX-nn"` ở ô tương ứng.

| Mã | Chỗ khác | Python | Go |
|---|---|---|---|
| FIX-01 | `Cache-Control` của `/static/*`, `/assets/*` | không gửi (trình duyệt tự đoán) | `?v=<mã build hiện tại>` → `public, max-age=31536000, immutable`; còn lại `no-cache` (hỏi lại bằng ETag → 304) |
| FIX-02 | `HEAD` trên route GET (`/login`, `/api/health`…) | 405 | như GET (không có thân) |
| FIX-03 | `POST /api/auth/login` với tên không tồn tại | trả lời ngay (~18 ms) | cùng thời gian như sai mật khẩu (băm giả) |
| FIX-04 | `POST /api/auth/setup` với tên sai quy tắc (`a b`, `<x>`, `token:x`) | 200, tạo tài khoản | 400 + câu lỗi của `validate_username` |
| FIX-05 | khởi động lại khi `RESET_AUTH=true` vẫn còn | xoá tài khoản lần nữa | chỉ xoá lần đầu (setting `reset_auth_applied`) |
| FIX-06 | nhiều lần băm Argon2 cùng lúc | không giới hạn | tối đa 2, còn lại chờ |
| FIX-07 | `POST /api/auth/2fa/setup` của tài khoản SSO (`auth_source='oidc'`) | 200, lưu khoá chờ | 400 "This account signs in with SSO — …" |
| FIX-08 | sai mật khẩu / mã ở `/api/auth/password`, `/2fa/disable`, `/2fa/backup-codes` | không tính vào khoá IP | tính như đăng nhập sai; IP đang khoá → 429 |
| FIX-09 | `session_ver` của tài khoản mới tạo | 1 | giờ Unix micro giây (cookie của tài khoản đã xoá không dùng được cho tài khoản mới cùng tên) |
| — | 422 `json_invalid`: `loc[1]` (vị trí) và `ctx.error` | câu của `json` Python | câu của `encoding/json` Go (cùng `type` / `msg`) |
| FIX-10 | `app_prefs.policy` là JSON không phải object | `/api/apps` → 500 | quy tắc mặc định |
| FIX-11 | `/api/health` có Token / phiên: `updates`, `apps.updates`, `last_checked` | luôn rỗng / 0 / "" | theo bộ đệm kiểm tra bản mới |
| — | câu lỗi khi không gọi được Docker (`/api/apps` 500 "Docker socket error: …", `/api/health` `error`, thao tác container 500) | câu của docker-py | câu của client Go (cùng mã + tiền tố; test chỉ so tiền tố) |
| — | câu lỗi mạng trong `update_cache.error` / `changelog_error` (`str(exc)[:180]`, "GitHub fetch error: …", "Cannot reach …") | câu của httpx | câu của `net/http` Go (lỗi HTTP / giới hạn / mã trạng thái thì giống hệt) |
| — | `User-Agent` gửi ra ngoài (trừ GitHub: cả hai `AppManager-Pro/0.4.0`) | `python-httpx/…` | `AppManager-Pro` |
| — | số trong tag dài > 18 chữ số (`99999999999999999999.1`) | so như số nguyên lớn | giữ ở MaxInt (vẫn nhận ra là tag phiên bản) |
| FIX-12 | `/ws/logs/{id}` của container TTY | mỗi byte 1 tin, ký tự ngoài ASCII thành `��` | khối ≤ 16 KB, không cắt giữa ký tự UTF-8 (nối các tin lại thì giống hệt với chữ ASCII) |
| — | `/ws/logs/{id}` container không có / lỗi Docker: phần sau "[AppManager Pro] Stream closed: " | câu của docker-py (`404 Client Error for http+docker://…`) | câu của client Go (`not found: No such container: …`) |
| FIX-13 | `auto_update_job`: `app_prefs.policy` hỏng | dừng cả vòng tự cập nhật | app đó dùng quy tắc mặc định |
| FIX-14 | `GET /api/history/{id}/log` id > 2^63 | 500 | 404 "Not found" |
| — | lịch `CronTrigger` ngay sau khi đổi sang giờ mùa hè (vd tuần / ngày đầu tiên sau 29/03 ở Europe/Berlin) | APScheduler 3 + zoneinfo bỏ qua 1 lượt (lỗi của APScheduler) | đúng lượt kế tiếp |
| — | Ảnh OpenAPI `go/internal/httpapi/apidocs/openapi.json` sau khi có trình sửa compose | tài liệu đã mô tả `GET /api/apps/{name}/compose`, `POST …/to-yaml`, `…/to-ui`, `…/duplicates` | route Go đã có; file ảnh chưa sinh lại (không có Python). Byte `raw_yaml` của `to-yaml` không khớp ruamel — xem dòng dump YAML |
| — | Email: câu lỗi kết nối / TLS / mạng (`SMTP: …`, cắt 180 ký tự) | câu của smtplib / ssl (`[Errno 111] Connection refused`) | câu của `net` / `crypto/tls` Go (lỗi máy chủ SMTP trả mã — đăng nhập, người gửi, người nhận, DATA — thì GIỐNG HỆT: `(535, b'…')`, `{'x@y': (550, b'…')}`, `(553, b'…', 'a@b')`) |
| — | Email: phần "phong bì" SMTP (tên sau EHLO, chữ hoa / thường của lệnh, tuỳ chọn `size=` / `BODY=8BITMIME` khi máy chủ quảng bá) | `ehlo <getfqdn()>`, `mail FROM:<…> size=N` | `EHLO <hostname>`, `MAIL FROM:<…> BODY=8BITMIME` (người nhận / nội dung thư / cách đăng nhập giống nhau) |
| — | Email: cách viết header / nội dung khi giải mã ra GIỐNG NHAU | Subject có chữ ngoài ASCII = `=?utf-8?q?…?=` + gấp dòng 78 ký tự; quoted-printable của `email` | `=?utf-8?b?…?=`, không gấp dòng (≤ 998); quoted-printable của `mime/quotedprintable` (chọn 7bit / 8bit / quoted-printable / base64 theo đúng luật của Python — `TestEncodeTextMatchesPython`) |
| — | Email: tên đăng nhập / mật khẩu SMTP có chữ ngoài ASCII | lỗi `'ascii' codec can't encode …` | gửi UTF-8 (máy chủ hỗ trợ thì đăng nhập được) |
| — | câu lỗi mạng khi gửi thông báo (`last.detail`, Gửi thử) | câu của httpx (`All connection attempts failed`…) | câu của `net/http` Go (lỗi HTTP `HTTP <mã>: <150 ký tự>` thì giống hệt) |
| — | cổng SMTP là chữ số "mũ / khoanh" (`²`, `①`: `isdigit()` đúng nhưng `int()` lỗi) | 400 "invalid literal for int() …" | 400 "Invalid SMTP port" |
| — | `events` của kênh là CHUỖI (sửa tay DB): `event in "…"` của Python là tìm chuỗi con | gửi khi tên sự kiện là chuỗi con | không gửi (coi như danh sách ký tự) |
| FIX-15 | SSO: dữ liệu nhà cung cấp sai kiểu (header / payload id_token không phải object, JWKS `keys` hỏng, `iss` không phải chuỗi, `exp` / `iat` không phải số, nonce / state ngoài ASCII, phản hồi token không phải object) | 500 | câu lỗi SSO dễ hiểu (redirect `/login?sso_error=…`); khoá JWKS hỏng thì bỏ qua |
| — | SSO: câu lỗi mạng không phân loại (`Connection to <host> failed: …`, `Cannot reach the provider's token endpoint: …`) | câu của httpx | câu của `net/http` Go (lỗi chứng chỉ / không kết nối được / mã HTTP / không phải JSON thì giống hệt) |
| — | Set-Cookie `amp_oidc` / xoá cookie: thứ tự + chữ hoa thường của thuộc tính, `expires=` khi xoá | Starlette (`expires=…; Max-Age=0; Path=…; SameSite=lax`) | `net/http` (`amp_oidc=; Path=…; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0; SameSite=Lax`); cùng tên / giá trị / Path / Max-Age |
| FIX-16 | `.ampbak` sửa tay sai kiểu (`version` chữ, `kdf` không phải object, thiếu `n` / `r` / `p`, `r` âm, nonce > 12 byte; phần tử tóm tắt không phải object) | 500 | 400 + câu lỗi tương ứng; tóm tắt coi như object rỗng |
| — | `.ampbak`: nén zlib (cùng mức 9) | byte nén của zlib C | byte nén của `compress/zlib` (giải nén ra giống hệt; file luôn khác nhau vì salt / nonce ngẫu nhiên) |
| — | `.ampbak` khôi phục `app_rules` khi phần đó là object thay vì danh sách (sửa tay) | duyệt khoá như danh sách | 500 |
| FIX-17 | Máy phụ trả JSON sai kiểu (`/api/apps` / `/api/backups` / `/api/health` không phải object, phần tử không phải object); `remote_servers` có phần tử hỏng | 500 | 502 "… did not answer like AppManager …" / bỏ phần tử hỏng |
| FIX-18 | Setting `vuln_trivy` không phải object (sửa tay) | `GET /api/vulns` 500 | coi như rỗng |
| — | Câu lỗi khi cài Trivy hỏng (`install_error`: pull image / tạo container / chép file) | câu của docker SDK Python | câu của API Docker do bản Go đọc (cùng nguyên nhân; câu của chính Trivy, vd tải DB lỗi, giống hệt) |
| — | `time` của cài đặt quét lỗ hổng chứa chữ số không phải ASCII (`٠٣:١٥`) | `\d` của Python nhận → lưu | bỏ qua (giữ giờ cũ) — giờ đó cũng không chạy lịch được ở Python |
| — | Báo cáo Trivy không phải JSON hợp lệ | `error` = câu của `json.JSONDecodeError` | câu của `encoding/json` Go |
| — | Câu lỗi kết nối máy phụ không phân loại (`Connection to <url> failed: …`) | câu của httpx | câu của `net/http` Go (mất kết nối trước khi trả lời = câu của httpx; chứng chỉ / không kết nối được / hết giờ / mã HTTP / không phải JSON thì giống hệt) |
| — | Số trong câu trả lời của máy phụ được chuyển tiếp (`1e5`, `1.50`) | `json.loads` rồi viết lại kiểu Python (`100000.0`, `1.5`) | giữ nguyên cách viết của máy phụ (máy phụ AppManager luôn viết kiểu Python nên thực tế giống) |
| — | Compose lint: CHỮ của lỗi cú pháp YAML (`syntax`/`tab`/`yaml_*`) và đôi khi dòng / cột / mã với YAML hỏng nặng | câu + vị trí của ruamel.yaml | câu của libyaml (yaml.v3) đã dịch sang câu ruamel khi có (`mapping values are not allowed here`, `found character … that cannot start any token`, khoá trùng…); 136 mẫu thường gặp cùng mã + dòng + cột. Riêng `  {web:` (flow mở trong khoá) ruamel nhận, libyaml báo lỗi |
| — | Thư mục Data: container phụ quét / kiểm thư mục | `python -c <_SCAN_SCRIPT>` trong image AppManager | `amp data-scan` / `amp data-check` (kết quả JSON giống hệt — `go test ./internal/datasetup`) |
| — | Thư mục Data: `reason` khi không tìm thấy container của AppManager / lỗi Docker | câu của docker SDK Python | câu của API Docker do bản Go đọc |
| — | Dọn SSD: câu lỗi Docker (`Prune failed: …`, `build_cache.error`, nhật ký / Lịch sử khi dọn theo lịch hỏng) | câu của docker SDK Python | câu của API Docker do bản Go đọc |
| FIX-19 | File `.json` mô tả bản sao lưu app sửa tay không phải object / trường sai kiểu | `GET /api/backups` + `POST /api/backups/restore` 500 | danh sách: coi như không có mô tả; khôi phục: 400 "Backup metadata is missing" / coi trường hỏng như rỗng |
| FIX-20 | Hardlink trong bản sao lưu app trỏ ra ngoài bằng `../` | khôi phục tạo hardlink ra ngoài thư mục app | 400 "Restore failed: Unsafe link in backup: …" |
| FIX-21 | Nhật ký Lịch sử khi lần cập nhật bị sập | dòng `[ERROR] Unexpected error: …` ghi 2 lần | ghi 1 lần |
| FIX-22 | Thời gian chờ healthcheck khi `Retries` = 0 | coi như thiếu (`or 3`) nên chờ như 3 lần | `0` là 0 lần thử lại; thiếu khoá vẫn là 3 (mặc định Docker). `Interval` 0 / thiếu vẫn 30s |
| FIX-23 | Rollback khi không gắn lại được tag image cũ nhưng còn bản sao lưu dữ liệu | vẫn `docker compose up` (tag, thường `latest`, vẫn trỏ vào image mới) | không `up` nếu file compose không đổi sang tag khác; báo `Cannot restore previous image` |
| FIX-24 | `docker compose up -d` khi cập nhật một service | luôn thêm `--remove-orphans` (có thể xoá container không khai báo trong file) | `--remove-orphans` chỉ khi cập nhật cả file, không có tên service. Rollback vẫn `--force-recreate --no-deps` |
| FIX-25 | Không sửa được tag trong compose (image `${VAR}`, không thấy service) | chỉ có trong log của job, không có dòng Lịch sử | Lịch sử `failed` với đúng câu lỗi |
| FIX-26 | Nối mạng phụ lỗi lúc tạo lại container docker run | id container mới chưa được gán nên rollback không xoá nó | vẫn xoá container đã tạo |
| FIX-27 | Helper tự cập nhật: gắn lại tag image cũ lỗi và file compose không đổi | vẫn `compose up` (tag thường vẫn trỏ image mới) | không `up`; báo `Cannot restore previous image`. File compose đã đổi chữ thì vẫn `up` |
| FIX-28 | Helper: image `repo@sha256:…` và file compose không đổi | vẫn `compose up` (không gắn được tag) | không `up`; log `image is pinned by digest`. Không bịa tag `latest`. File đã đổi thì vẫn `up` |
| FIX-29 | File kết quả tự cập nhật khi ghi Lịch sử lỗi | xoá file trước khi ghi → mất kết quả | giữ file (đổi tên claimed về lại) để lần sau ghi tiếp. JSON hỏng vẫn bỏ |
| FIX-30 | Bấm tự cập nhật lần hai trong 20 phút | ghi đè job, không có dòng Lịch sử cho lần trước | helper còn sống → `A self-update is already running. Please wait for it to finish.`; helper đã chết → Lịch sử `failed` rồi mới thay job |
| FIX-31 | Nhật ký Lịch sử của lần tự cập nhật thành công | dòng ngắn "Helper launched" có thể ghi đè nhật ký dài của helper | không gắn log ngoài khi `ok` và `self_update`. Lần thất bại vẫn gắn |
| FIX-32 | `compose_original` lúc helper sửa compose của chính AppManager | chỉ trong bộ nhớ; sập sau khi ghi file thì mất bản cũ | ghi vào file job trước khi sửa YAML |
| FIX-33 | `window` = 0 trong file job của helper | coi như thiếu → 120 giây (`int(x or 120)`) | `0` là 0; thiếu khoá hoặc số âm vẫn 120 |
| FIX-34 | Lệnh `docker compose` của helper | không có `-p` / `--env-file` | có `-p <compose_project>` và `--env-file <dir>/stack.env` khi có nhãn project và file env. Không có nhãn thì như Python |
| — | File job tự cập nhật | không có khoá `compose_project` | thêm `compose_project` (chuỗi rỗng nếu không có nhãn) ngay sau `service`. Helper Python bỏ qua khoá lạ |
| — | Mạng chính khi `NetworkMode` không có trong `Networks` (hiếm) | mạng đầu tiên theo thứ tự JSON của Docker | tên mạng nhỏ nhất (thứ tự JSON mất sau khi giải `map`) |
| — | Tự cập nhật chính AppManager (compose hoặc docker run) | container phụ chạy `python -m app.self_update_helper` | container phụ chạy `amp self-update-helper` (image Go không có module Python). Probe `/login` trong container mới vẫn là `python -c` — image đợt 5 phải có `python`, nếu không bản Go mới bị rollback |
| — | Dump YAML khi deploy / convert (file mới, không có bản gốc) và service compose viết một dòng `{…}` | ruamel giữ chú thích, ngoặc, dòng trống | yaml.v4 (Encoder, thụt lề 2 — cùng dạng yaml.v3 cũ) viết lại cả file. File dạng khối khi sửa form hoặc helper thêm volume/env thì chỉ vá dòng vừa đổi (FIX-35…39) — byte phần không sửa khớp file gốc. Đổi một trường của cổng/volume dạng map thì vá đúng dòng đó (`host_ip`, `type` còn). Thêm/bớt một mục dạng map thì dump cả file để không mất khoá thừa |
| — | Thứ tự cờ trong lệnh `docker run` (cổng, nhãn, env, mạng phụ) | thứ tự dict Python | tên được sắp (map Go không giữ thứ tự) |
| — | Khôi phục bản sao lưu app của container docker run (`run_snapshot`, không có compose) | tạo lại container từ cấu hình đã lưu | cùng việc (bước 4.3). Riêng mạng chính khi `NetworkMode` không nằm trong danh sách mạng: xem dòng trên |
| — | Sửa `image` trong docker-compose.yml khi khôi phục (chỉ image khác, bản sao lưu không có compose) | ruamel ghi lại CẢ file (có thể đổi thụt lề danh sách, bỏ ngoặc của giá trị mới) | chỉ thay giá trị trên dòng đó (giữ kiểu ngoặc) hoặc thêm 1 dòng `image:`; dữ liệu YAML sau khi sửa giống hệt (`TestSetServiceImageMatchesPython`); giá trị nhiều dòng / có anchor / service dạng `{…}` không có image thì dựng lại cả file bằng yaml.v3 |
| — | Khôi phục bản sao lưu app: câu lỗi hệ thống / Docker trong `log` / `warning` (`[ERROR] …`, `Restore failed: [Errno …]`, `Backup failed: …`) | câu của Python / docker SDK | câu của Go / API Docker (câu của `docker pull` / `docker compose` giống hệt vì cả 2 bản gọi cùng lệnh) |
| — | Bản sao lưu app có FIFO trong mount cài đặt | `open()` FIFO → treo | bỏ qua (chỉ đọc file thường / symlink) |
| — | File nén `.tar.gz` của bản sao lưu app: thứ tự byte / định dạng header (PAX của tarfile vs USTAR / PAX của Go), tên file trong header gzip | | cùng danh sách mục (tên, kiểu, quyền, cỡ, link, mtime — `TestCreateMatchesPython`); 2 bản đọc / khôi phục được file của nhau |
