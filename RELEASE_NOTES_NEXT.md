# Ghi chú cho bản phát hành kế tiếp — mỗi dòng bắt đầu bằng "- "
- Phone layout: bottom-sheet windows (update, deploy, logs, ...) now float 8 px from the screen edges with rounded bottom corners, so the iPhone's curved screen corners no longer cut them off.
- Update window: the "installed → new" versions sit on their own line, so long versions (e.g. `1.1.23-beta.19 → 1.1.23-beta.21`) no longer wrap on a phone; when the app is already on the newest version only one version is shown.
- Compose editor: saving a compose file that does not change the app (comments, other services, saving it unchanged) now finishes in about a second instead of waiting the full health-check time, because the running container was not recreated.
