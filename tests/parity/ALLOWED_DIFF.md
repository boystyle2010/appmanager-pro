# Sai khác được phép giữa bản Python và bản Go

Mỗi dòng ứng với một `FIX-nn` trong `docs/go/PLAN.md` mục 7. Test hộp đen gắn `py_bug="FIX-nn"` ở ô tương ứng.

| Mã | Chỗ khác | Python | Go |
|---|---|---|---|
| FIX-01 | `Cache-Control` của `/static/*`, `/assets/*` | không gửi (trình duyệt tự đoán) | `?v=<mã build hiện tại>` → `public, max-age=31536000, immutable`; còn lại `no-cache` (hỏi lại bằng ETag → 304) |
| FIX-02 | `HEAD` trên route GET (`/login`, `/api/health`…) | 405 | như GET (không có thân) |
