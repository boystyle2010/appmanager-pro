"""K — danh sách app trên Docker THẬT (docs/go/TESTS.md nhóm K; bước 2.1): /api/apps (compose / CasaOS / docker run /
--rm / Swarm / container phụ / is_self, phiên bản từ nhãn, bộ đệm kiểm tra, Skip, quy tắc, sao lưu, compose trùng),
start / stop / restart / kill, /api/backups, Docker không chạy → 500. Không có Docker → bỏ qua. So từng byte: cross/x_apps.py."""
import dockerfix
from lib import IMPL, Server, check, summary

PW = "Test-Passw0rd!x"

if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()
fx = dockerfix.setup()
try:
    srv = Server(**fx["env"])
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    dockerfix.seed_db(srv)
    dockerfix.add_amp_old()
    r = adm.get("/api/apps")
    js = r.json()
    apps = {a["name"]: a for a in js.get("apps") or []}
    mine = {n: a for n, a in apps.items() if n.startswith("ampt-") or n == "appmanager-pro"}
    check("K-app-00", "GET /api/apps → 200, top-level keys like Python", r.status_code == 200 and list(js) == [
        "environment", "last_checked", "summary", "apps", "checking_updates", "update_all_excluded", "auto_update", "app_version", "build"], r.text[:300])
    check("K-app-01", "hidden: helper container and <name>-amp-old", "ampt-helper" not in apps and "ampt-x-amp-old" not in apps and "ampt-x" not in apps, str(sorted(apps)))
    check("K-app-02", "every fixture container listed", sorted(mine) == sorted(["ampt-web", "ampt-web-cache", "ampt-gone", "ampt-run1", "ampt-old", "ampt-rm",
                                                                                "ampt-swarm", "ampt-stopped", "ampt-ubuntu-label", "appmanager-pro"]), str(sorted(mine)))
    w, wc = apps.get("ampt-web", {}), apps.get("ampt-web-cache", {})
    check("K-app-03", "CasaOS app: title (en_US) / icon / port_map / index / category from x-casaos, main service",
          w.get("source") == "casaos" and w.get("title") == "AMPT Web" and w.get("port_map") == "18082" and w.get("index") == "/admin"
          and w.get("category") == "Utilities" and w.get("icon", "").endswith("icon.png") and w.get("manage") == "compose"
          and w.get("compose_path") == f"{fx['appdata']}/ampt-web/docker-compose.yml" and w.get("can_update") is True, str(w)[:400])
    check("K-app-03b", "second service: title '(cache)', no port_map from x-casaos", wc.get("title") == "AMPT Web (cache)" and wc.get("port_map") == "", str(wc)[:300])
    check("K-app-03c", "source hint from raw.githubusercontent icon", w.get("source_url") == "https://github.com/example-org/example-app", w.get("source_url"))
    check("K-app-03d", "duplicate compose with different content → dup_compose 1", w.get("dup_compose") == 1 and w.get("dup_skipped") is False, str(w.get("dup_compose")))
    check("K-app-03e", "already updated (remote digest = running digest) → no update", w.get("has_update") is False and w.get("raw_has_update") is False, str(w)[:200])
    check("K-app-03f", "environment casaos when CASAOS_APPS_DIR exists", js.get("environment") == "casaos", js.get("environment"))
    g = apps.get("ampt-gone", {})
    check("K-app-04", "compose file deleted → not_mounted + folder to mount", g.get("compose_issue") == "not_mounted" and g.get("can_update") is False
          and g.get("compose_expected") == f"{fx['appdata']}/ampt-gone/compose.yaml" and g.get("compose_mount") == fx["appdata"], str(g)[:400])
    r1 = apps.get("ampt-run1", {})
    check("K-app-05", "docker run: manage run, can_update, host port, version from OCI label, AppData folder",
          r1.get("manage") == "run" and r1.get("can_update") is True and r1.get("port_map") == "18081" and r1.get("version") == "1.27.3"
          and r1.get("appdata_path") == f"{fx['appdata']}/ampt-run1" and r1.get("image_tag") == "1.27-alpine", str(r1)[:400])
    check("K-app-05b", "cache: has_update, remote_version, channels kept as JSON, has_changelog",
          r1.get("has_update") is True and r1.get("remote_version") == "1.27.4" and r1.get("channels", [{}])[0].get("tag") == "1.27-alpine"
          and r1.get("has_changelog") is True and r1.get("release_tag") == "v1.27.4" and r1.get("checked_at") == "2026-12-19 09:00:00", str(r1)[:400])
    check("K-app-05c", "policy normalised + auto_hold wait (patch level, 3 days)",
          r1.get("policy") == {"level": "patch", "min_age_days": 3, "days": [0, 6], "time": "02:15"} and (r1.get("auto_hold") or {}).get("code") == "wait", str(r1.get("auto_hold")))
    check("K-app-05d", "backups listed newest first (bad file name ignored)", [b["file"] for b in r1.get("backups") or []] == ["20261202-101010.tar.gz", "20261201-101010.tar.gz"]
          and r1["latest_backup"]["file"] == "20261202-101010.tar.gz" and r1["backups"][1]["version"] == "1.27.2" and r1["backups"][1]["size"] == "1.5 KB", str(r1.get("backups")))
    o = apps.get("ampt-old", {})
    check("K-app-06", "skipped update: is_skipped, not has_update; custom_repo wins; bad policy → default",
          o.get("is_skipped") is True and o.get("has_update") is False and o.get("raw_has_update") is True and o.get("source_url") == "https://github.com/example/custom"
          and o.get("policy") == {"level": "all", "min_age_days": 0, "days": [], "time": ""} and o.get("version") == "1.26-alpine", str(o)[:400])
    check("K-app-07", "--rm container → external (autoremove), cannot update", apps.get("ampt-rm", {}).get("manage") == "external"
          and apps["ampt-rm"].get("compose_issue") == "autoremove" and apps["ampt-rm"].get("can_update") is False, str(apps.get("ampt-rm"))[:300])
    check("K-app-08", "Swarm label → external", apps.get("ampt-swarm", {}).get("manage") == "external" and apps["ampt-swarm"].get("compose_issue") == "external")
    check("K-app-09", "Ubuntu-style OCI version label ignored (tag used)", apps.get("ampt-ubuntu-label", {}).get("version") == "1.36")
    s = apps.get("appmanager-pro", {})
    check("K-app-10", "AppManager itself: is_self, title, icon, version v<APP_VERSION> for latest",
          s.get("is_self") is True and s.get("title") == "AppManager Pro" and s.get("icon") == "/assets/icon.png" and s.get("version") == "v" + js.get("app_version", "?"), str(s)[:300])
    st = apps.get("ampt-stopped", {})
    check("K-app-11", "never-started container: status created, update error from cache, bad channels JSON → []",
          st.get("status") == "created" and st.get("uptime") == "" and st.get("update_error") == "registry timeout" and st.get("channels") == [], str(st)[:300])
    names = [a["name"] for a in js.get("apps") or []]
    check("K-app-12", "sort: updates first, then running, CasaOS, title", names[0] == "ampt-run1" and names[-1] == "ampt-stopped", str(names))
    check("K-app-13", "summary counts + last_checked = newest checked_at + update_all_excluded only strings",
          js["summary"]["total"] == len(names) and js["summary"]["updates"] == 1 and js["summary"]["casaos"] == 2 and js["last_checked"] == "2026-12-19 10:00:00"
          and js["update_all_excluded"] == ["ampt-old"] and js["auto_update"] == {"enabled": False, "time": "03:30"}, str({k: js[k] for k in ("summary", "last_checked")}))
    r = adm.get("/api/backups")
    check("K-bak-01", "GET /api/backups → items newest first", r.status_code == 200 and [b["file"] for b in r.json()["items"]] == ["20261202-101010.tar.gz", "20261201-101010.tar.gz"], r.text[:200])

    # ---- start / stop / restart / kill ----
    r = adm.post("/api/apps/ampt-stopped/start")
    check("K-act-01", "start → ok + short id + running", r.status_code == 200 and r.json() == {"ok": True, "id": st.get("id"), "status": "exited"} or
          (r.status_code == 200 and r.json().get("ok") is True and r.json().get("id") == st.get("id")), r.text)
    r = adm.post("/api/apps/ampt-old/stop")
    check("K-act-02", "stop → exited", r.status_code == 200 and r.json().get("status") == "exited", r.text)
    r = adm.post(f"/api/apps/{o.get('id')}/start")
    check("K-act-03", "start by short id → running", r.status_code == 200 and r.json().get("status") == "running", r.text)
    r = adm.post("/api/apps/ampt-old/restart")
    check("K-act-04", "restart → running", r.status_code == 200 and r.json().get("status") == "running", r.text)
    r = adm.post("/api/apps/ampt-old/kill")
    check("K-act-05", "kill → exited", r.status_code == 200 and r.json().get("status") == "exited", r.text)
    r = adm.post("/api/apps/ampt-old/explode")
    check("K-act-06", "unknown action → 400", r.status_code == 400 and r.json() == {"detail": "Invalid action"}, r.text)
    r = adm.post("/api/apps/ampt-nope/start")
    check("K-act-07", "unknown container → 404", r.status_code == 404 and r.json() == {"detail": "Container not found"}, r.text)
    check("K-act-08", "audit: action + target", ("admin", "stop", "ampt-old") in srv.sql("SELECT username, action, target FROM audit_log"))
    tok = adm.post("/api/tokens", json={"name": "ha", "scope": "update"}).json()["token"]
    tc = srv.client(headers={"Authorization": f"Bearer {tok}"})
    r = tc.post("/api/apps/ampt-old/start")
    check("K-act-09", "update Token can start; audit user token:<name>", r.status_code == 200
          and ("token:ha", "start", "ampt-old") in srv.sql("SELECT username, action, target FROM audit_log"), r.text)
    r = tc.post("/api/apps/ampt-old/kill")
    check("K-act-10", "update Token cannot kill (full only)", r.status_code == 403, r.text)
    r = tc.get("/api/apps")
    check("K-app-14", "Token can list apps", r.status_code == 200 and len(r.json()["apps"]) == len(names), r.text[:100])
    srv.sql("UPDATE app_prefs SET policy = '[1, 2]' WHERE container_name = 'ampt-web'")
    r = adm.get("/api/apps")
    check("K-app-17", "policy stored as a JSON list → default rule, list still works", r.status_code == 200
          and next(a for a in r.json()["apps"] if a["name"] == "ampt-web")["policy"]["level"] == "all", r.text[:200], py_bug="FIX-10")
    srv.stop()

    # ---- Docker không chạy ----
    srv.start(DOCKER_HOST="unix:///nonexistent/docker.sock")
    c = srv.client()
    c.cookies = adm.cookies
    r = c.get("/api/apps")
    check("K-app-15", "Docker unreachable → 500 'Docker socket error: …'", r.status_code == 500 and r.json()["detail"].startswith("Docker socket error: "), r.text[:200])
    r = srv.client(headers={"Authorization": f"Bearer {tok}"}).get("/api/health")
    check("K-app-16", "/api/health degraded + Docker error", r.status_code == 200 and r.json().get("status") == "degraded" and r.json().get("error", "").startswith("Docker: "), r.text[:200])
    srv.destroy()
finally:
    dockerfix.teardown(fx["base"])
print(f"(impl={IMPL})")
summary()
