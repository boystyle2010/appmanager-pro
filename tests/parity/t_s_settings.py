"""S — Cài đặt chung + lịch (docs/go/TESTS.md nhóm L-set / S; bước 3.1): GET/POST /api/settings (thứ tự khoá, kẹp giá trị,
giờ HH:MM, 422, Token GitHub, nhật ký), giờ dọn SSD kế tiếp theo lịch (hằng ngày / thứ / ngày 1), Lịch sử + nhật ký
/api/history/{id}/log, kiểm tra bản mới lúc khởi động (bộ đệm trống / cũ hơn 1 giờ / còn mới) trên Docker thật
(mạng ra ngoài bị chặn → mỗi app có dòng update_cache báo lỗi)."""
import time
from datetime import datetime, timedelta, timezone

import dockerfix
from lib import Server, check, summary

PW = "Test-Passw0rd!x"
KEYS = ["check_interval_hours", "auto_update_enabled", "auto_update_time", "prune_old_images", "auto_rollback", "health_wait_seconds",
        "auto_prune_enabled", "auto_prune_freq", "auto_prune_weekday", "auto_prune_time", "auto_prune_images", "auto_prune_cache",
        "auto_prune_last", "backup_before_update", "backup_max_mb", "backup_file_max_mb", "backup_keep", "has_github_token",
        "auto_prune_next_run"]
NOPROXY = {"HTTPS_PROXY": "http://127.0.0.1:9", "HTTP_PROXY": "http://127.0.0.1:9", "https_proxy": "http://127.0.0.1:9",
           "http_proxy": "http://127.0.0.1:9", "NO_PROXY": "", "no_proxy": ""}


def next_run(hh, mm, weekday=None, monthly=False):
    now = datetime.now()
    for i in range(0, 400):
        d = (now + timedelta(days=i)).replace(hour=hh, minute=mm, second=0, microsecond=0)
        if d < now.replace(microsecond=0) or (d == now and False):
            continue
        if weekday is not None and d.weekday() != weekday:
            continue
        if monthly and d.day != 1:
            continue
        return d.strftime("%Y-%m-%d %H:%M")


docker = dockerfix.docker_ok()
if docker:
    dockerfix.sh("docker", "rm", "-f", "amps-one", check=False)
    dockerfix.sh("docker", "create", "--name", "amps-one", dockerfix.BUSY, "true")
srv = Server(**NOPROXY)
try:
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    r = adm.get("/api/settings")
    js = r.json()
    check("S-set-01", "GET /api/settings → settings (keys in Python order) + history", r.status_code == 200 and list(js) == ["settings", "history"]
          and list(js["settings"]) == KEYS, r.text[:300])
    check("S-set-02", "defaults", js["settings"] == {"check_interval_hours": 6, "auto_update_enabled": False, "auto_update_time": "03:30",
          "prune_old_images": True, "auto_rollback": True, "health_wait_seconds": 25, "auto_prune_enabled": False, "auto_prune_freq": "weekly",
          "auto_prune_weekday": 6, "auto_prune_time": "04:00", "auto_prune_images": "dangling", "auto_prune_cache": True, "auto_prune_last": "",
          "backup_before_update": True, "backup_max_mb": 2048, "backup_file_max_mb": 50, "backup_keep": 3, "has_github_token": False,
          "auto_prune_next_run": ""}, str(js["settings"]))

    def save(**kw):
        return adm.post("/api/settings", json=kw)
    r = save(check_interval_hours=0, health_wait_seconds=500, auto_prune_weekday=9, backup_max_mb=1, backup_file_max_mb=99999,
             backup_keep=0, auto_update_time="7:5", auto_prune_time="25:00", auto_prune_freq="yearly", auto_prune_images="everything",
             github_token="  ghp_x  ", auto_update_enabled=True)
    st = r.json().get("settings", {})
    check("S-set-03", "POST clamps numbers, HH:MM normalised / invalid → default, unknown freq / images → default",
          r.status_code == 200 and list(r.json()) == ["ok", "settings"] and st.get("check_interval_hours") == 1 and st["health_wait_seconds"] == 120
          and st["auto_prune_weekday"] == 6 and st["backup_max_mb"] == 50 and st["backup_file_max_mb"] == 10240 and st["backup_keep"] == 1
          and st["auto_update_time"] == "07:05" and st["auto_prune_time"] == "04:00" and st["auto_prune_freq"] == "weekly"
          and st["auto_prune_images"] == "dangling" and st["has_github_token"] is True and st["auto_update_enabled"] is True, r.text[:500])
    check("S-set-04", "github_token stored stripped", srv.sql("SELECT value FROM settings WHERE key='github_token'") == [("ghp_x",)])
    r = save(check_interval_hours=200, auto_prune_weekday=-3, auto_update_time=" 3 : 4", health_wait_seconds="15", backup_keep=True)
    st = r.json().get("settings", {})
    check("S-set-05", "200 → 168, -3 → 0, ' 3 : 4' → 03:04, lax int ('15', true), github_token omitted → kept",
          st.get("check_interval_hours") == 168 and st["auto_prune_weekday"] == 0 and st["auto_update_time"] == "03:04"
          and st["health_wait_seconds"] == 15 and st["backup_keep"] == 1 and st["has_github_token"] is True and st["auto_update_enabled"] is False, r.text[:400])
    r = save(github_token="", auto_update_time="3.0:00", auto_prune_time="-0:7")
    st = r.json().get("settings", {})
    check("S-set-06", "github_token '' clears; '3.0:00' → default 03:30; '-0:7' → 00:07",
          st.get("has_github_token") is False and st["auto_update_time"] == "03:30" and st["auto_prune_time"] == "00:07", r.text[:400])
    r = save(check_interval_hours="abc")
    check("S-set-07", "bad int → 422 int_parsing at body.check_interval_hours", r.status_code == 422
          and r.json()["detail"][0]["loc"] == ["body", "check_interval_hours"] and r.json()["detail"][0]["type"] == "int_parsing", r.text)
    r = save(auto_update_enabled="maybe", backup_keep=1.5)
    check("S-set-08", "bad bool + float int → two 422 errors in field order", r.status_code == 422
          and [e["loc"][1] for e in r.json()["detail"]] == ["auto_update_enabled", "backup_keep"], r.text)
    r = adm.post("/api/settings", json=[1])
    check("S-set-09", "body not an object → 422", r.status_code == 422, r.text)
    acts = [i for i in adm.get("/api/audit").json().get("items", []) if i.get("action") == "settings_saved"]
    check("S-set-10", "audit settings_saved per successful save (3)", len(acts) == 3, str(len(acts)))

    # ---- lịch dọn SSD ----
    soon = datetime.now() + timedelta(minutes=90)
    hh, mm = soon.hour, soon.minute
    r = save(auto_prune_enabled=True, auto_prune_freq="daily", auto_prune_time=f"{hh}:{mm}")
    nr = r.json()["settings"]["auto_prune_next_run"]
    check("S-pr-01", "daily prune → next run today / tomorrow at that time", nr == next_run(hh, mm), f"{nr} vs {next_run(hh, mm)}")
    r = save(auto_prune_enabled=True, auto_prune_freq="weekly", auto_prune_weekday=2, auto_prune_time="04:00")
    nr = r.json()["settings"]["auto_prune_next_run"]
    check("S-pr-02", "weekly (Wednesday 04:00)", nr == next_run(4, 0, weekday=2), f"{nr} vs {next_run(4, 0, weekday=2)}")
    r = save(auto_prune_enabled=True, auto_prune_freq="monthly", auto_prune_time="23:59")
    nr = r.json()["settings"]["auto_prune_next_run"]
    check("S-pr-03", "monthly → day 1", nr == next_run(23, 59, monthly=True), f"{nr} vs {next_run(23, 59, monthly=True)}")
    r = save(auto_prune_enabled=True, auto_prune_images="off", auto_prune_cache=False)
    check("S-pr-04", "nothing to clean (images off + no cache) → no schedule", r.json()["settings"]["auto_prune_next_run"] == "", r.text[:200])
    r = save(auto_prune_enabled=False)
    check("S-pr-05", "disabled → no schedule", r.json()["settings"]["auto_prune_next_run"] == "")
    srv.sql("INSERT INTO settings (key, value) VALUES ('auto_prune_enabled', 'true') ON CONFLICT(key) DO UPDATE SET value = 'true'")
    srv.sql("INSERT INTO settings (key, value) VALUES ('auto_prune_time', 'x') ON CONFLICT(key) DO UPDATE SET value = 'x'")
    srv.sql("INSERT INTO settings (key, value) VALUES ('auto_prune_freq', 'daily') ON CONFLICT(key) DO UPDATE SET value = 'daily'")
    srv.restart()
    adm = srv.client()
    adm.post("/api/auth/login", json={"username": "admin", "password": PW})
    nr = adm.get("/api/settings").json()["settings"]["auto_prune_next_run"]
    check("S-pr-06", "after restart: schedule from settings; bad stored time → 04:00", nr == next_run(4, 0), f"{nr} vs {next_run(4, 0)}")

    # ---- Lịch sử ----
    srv.sql("INSERT INTO update_history (container_name, app_title, from_version, to_version, mode, status, message, log) "
            "VALUES ('a', 'A', '1', '2', 'manual', 'success', 'ok', 'line1\nline2')")
    srv.sql("INSERT INTO update_history (container_name, app_title, from_version, to_version, mode, status, message) "
            "VALUES ('b', 'B', '', '', 'auto', 'failed', 'x')")
    h = adm.get("/api/settings").json()["history"]
    check("S-his-01", "history newest first, has_log bool, key order", [x["container_name"] for x in h[:2]] == ["b", "a"] and h[0]["has_log"] is False
          and h[1]["has_log"] is True and list(h[0]) == ["id", "container_name", "app_title", "from_version", "to_version", "mode", "status",
                                                          "message", "created_at", "has_log"], str(h[:2]))
    r = adm.get(f"/api/history/{h[1]['id']}/log")
    check("S-his-02", "log of a history row", r.status_code == 200 and list(r.json()) == ["id", "app_title", "status", "message", "created_at", "log"]
          and r.json()["log"] == "line1\nline2", r.text)
    r = adm.get(f"/api/history/{h[0]['id']}/log")
    check("S-his-03", "row without log → log ''", r.status_code == 200 and r.json()["log"] == "", r.text)
    r = adm.get("/api/history/99999/log")
    check("S-his-04", "unknown id → 404 Not found", r.status_code == 404 and r.json() == {"detail": "Not found"}, r.text)
    r = adm.get("/api/history/abc/log")
    check("S-his-05", "id not int → 422 at path.history_id", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["path", "history_id"], r.text)
    r = adm.get("/api/history/99999999999999999999999/log")
    check("S-his-06", "huge id → 404 (Python: 500 OverflowError in sqlite)", r.status_code == 404 and r.json() == {"detail": "Not found"}, r.text, py_bug="FIX-14")

    # ---- kiểm tra bản mới lúc khởi động (Docker thật) ----
    if docker:
        def cache():
            return dict(srv.sql("SELECT container_name, checked_at FROM update_cache"))
        srv.sql("DELETE FROM update_cache")
        srv.restart()
        t0 = time.time()
        while time.time() - t0 < 60 and "amps-one" not in cache():
            time.sleep(1)
        c1 = cache()
        check("S-start-01", "empty cache → check all apps a few seconds after start (error row when offline)", "amps-one" in c1
              and srv.sql("SELECT error != '' FROM update_cache WHERE container_name='amps-one'") == [(1,)], str(c1)[:300])
        srv.restart()
        time.sleep(10)
        check("S-start-02", "fresh cache (< 1 h) → no re-check after restart", cache().get("amps-one") == c1.get("amps-one"), f"{c1.get('amps-one')} → {cache().get('amps-one')}")
        srv.sql("UPDATE update_cache SET checked_at = ?", ((datetime.now(timezone.utc) - timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M:%S+00:00"),))
        old = cache().get("amps-one")
        srv.restart()
        t0 = time.time()
        while time.time() - t0 < 60 and cache().get("amps-one") == old:
            time.sleep(1)
        check("S-start-03", "cache older than 1 h → re-check after restart", cache().get("amps-one") != old, f"{old} → {cache().get('amps-one')}")
        srv.sql("UPDATE update_cache SET checked_at = '2026-12-19 09:00:00'")
        srv.restart()
        t0 = time.time()
        while time.time() - t0 < 60 and cache().get("amps-one") == "2026-12-19 09:00:00":
            time.sleep(1)
        check("S-start-04", "checked_at without time zone (Python: TypeError) → re-check", cache().get("amps-one") != "2026-12-19 09:00:00", str(cache().get("amps-one")))
finally:
    srv.destroy()
    if docker:
        dockerfix.sh("docker", "rm", "-f", "amps-one", check=False)
summary()
