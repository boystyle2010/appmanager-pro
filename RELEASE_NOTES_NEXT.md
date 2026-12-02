# Ghi chú cho bản phát hành kế tiếp — mỗi dòng bắt đầu bằng "- "
- **Home OS embed mode:** opened from Home OS as its core *Apps* app (`/?embed=homeos&theme=dark|light&accent=%23hex`), AppManager shows a "‹ Home OS" back button in its header, follows the Home OS light / dark theme and accent colour for that window (the device's own settings are not changed) and tells Home OS when the app list changes so update badges refresh.
- **Deep link to one app:** `/?app=<container name>` opens that app's details / update window directly (used by Home OS "Open in AppManager").
- **`EMBED_ORIGINS`** (optional): pages allowed to embed AppManager directly in a frame (CSP `frame-ancestors`); Home OS normally opens AppManager through its same-origin proxy and does not need it.
