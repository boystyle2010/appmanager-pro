"""L — log container, lịch sử tài nguyên, dung lượng Docker, WebSocket trên Docker THẬT (docs/go/TESTS.md nhóm L; bước 2.4):
GET /api/apps/{name}/logs (khoảng / tìm / mức / ANSI / limit / lỗi), /logs/download (luồng, tên file, bỏ mã màu, nhật ký),
/api/system/history, /api/system/storage, /ws/logs/{id}, /ws/task-manager (đăng nhập / Origin / mã đóng).
Không có Docker → bỏ qua. So từng byte giữa hai bản: cross/x_logs.py."""
import json
import re
import time

import dockerfix
from lib import Server, check, summary
from logfix import P, setup_containers, teardown_containers, ws_collect

PW = "Test-Passw0rd!x"


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()
setup_containers()
srv = Server()
try:
    adm = srv.client()
    assert adm.post("/api/auth/setup", json={"username": "admin", "password": PW, "confirm_password": PW}).status_code == 200
    cookie = adm.cookies.get("amp_session")
    name = P + "log"

    # ---- GET /logs ----
    r = adm.get(f"/api/apps/{name}/logs")
    js = r.json() if r.status_code == 200 else {}
    check("L-log-01", "GET /logs → keys in Python order, range 1h default", r.status_code == 200 and list(js) == [
        "name", "range", "q", "level", "scanned", "capped", "matched", "truncated", "text"] and js["range"] == "1h" and js["level"] == "", r.text[:300])
    lines = js.get("text", "").split("\n")
    check("L-log-02", "every line has Docker timestamp; ANSI kept in text; \\r splits the line (splitlines)",
          all(re.match(r"^\d{4}-\d\d-\d\dT", ln) for ln in lines[:-1] if ln != "after cr") and "\x1b[31mERROR" in js.get("text", "")
          and any(ln == "after cr" for ln in lines) and js["text"].endswith("\n"), repr(js.get("text", "")[:400]))
    check("L-log-03", "scanned = lines (\\r counts as a break), matched = scanned without filter, no truncate (limit 2000)",
          js.get("scanned") == js.get("matched") == len(lines) - 1 and js.get("truncated") is False and js.get("capped") is False, str({k: js.get(k) for k in ("scanned", "matched")}))
    check("L-log-04", "invalid UTF-8 (Docker json-file already turns each bad byte into U+FFFD)", "bad bytes \ufffd\ufffd and \ufffd\ufffd end" in js.get("text", ""), repr([ln for ln in lines if "bad" in ln]))
    check("L-log-05", "stdout + stderr both read", any(ln.endswith("filler 120") for ln in lines) and any(ln.endswith("deprecated: old api") for ln in lines), repr(lines[-3:]))

    def body(**q):
        r = adm.get(f"/api/apps/{name}/logs", params=q)
        return r, (r.json() if r.status_code == 200 else {})

    def texts(js):
        return [re.sub(r"^\S+ ", "", ln, count=1) for ln in js.get("text", "").split("\n") if ln]

    r, e = body(level="error")
    t = texts(e)
    check("L-log-06", "level=error: ERROR (inside ANSI), Traceback + indented lines, [E], ſegfault (re.I: ſ = s); not 'éerror'",
          t == ["\x1b[31mERROR\x1b[0m something broke", "Traceback (most recent call last):", '  File "x.py", line 1', "    raise Foo",
                "[E] short error", "app \u017fegfault here"], repr(t))
    r, wv = body(level="warn")
    t = texts(wv)
    check("L-log-07", "level=warn = warnings + errors (stderr 'deprecated' included)",
          "WARNING: disk almost full" in t and "level=warn msg=slow" in t and "deprecated: old api" in t and "[E] short error" in t
          and "plain line one" not in t and len(t) == 9, repr(t))
    r, q1 = body(q="FOO -baz")
    check("L-log-08", "q: words all present (case-insensitive), -word excludes", texts(q1) == ["    raise Foo", "foo only"], repr(texts(q1)))
    r, q2 = body(q="error something")
    check("L-log-09", "search ignores ANSI codes", texts(q2) == ["\x1b[31mERROR\x1b[0m something broke"], repr(texts(q2)))
    r, q3 = body(q="οδος")
    check("L-log-10", "Unicode lower (final sigma like Python str.lower)", len(texts(q3)) == 1 and "ΟΔΟΣ" in texts(q3)[0], repr(texts(q3)))
    r, q4 = body(q="osc gone")
    check("L-log-11", "OSC title sequence stripped for search, kept in text", len(texts(q4)) == 1 and "\x1b]0;title\x07" in texts(q4)[0], repr(texts(q4)))
    r, l50 = body(limit="10")
    t = texts(l50)
    check("L-log-12", "limit < 50 → 50 newest lines, truncated true, matched = all", len(t) == 50 and t == texts(js)[-50:] and l50.get("truncated") is True
          and l50.get("matched") == js.get("matched"), str(len(t)))
    r, l0 = body(limit="0")
    check("L-log-13", "limit=0 → 2000 (Python `or`)", l0.get("truncated") is False and len(texts(l0)) == js.get("matched"), str(l0.get("truncated")))
    r, lbig = body(limit=" 1_000.00 ")
    check("L-log-14", "limit lax int (spaces, _, .00) accepted", r.status_code == 200 and lbig.get("matched") == js.get("matched"), r.text[:200])
    r, lhuge = body(limit="99999999999999999999999")
    check("L-log-15", "huge limit → capped 5000", r.status_code == 200 and lhuge.get("truncated") is False, r.text[:200])
    r, _ = body(limit="abc")
    check("L-log-16", "limit=abc → 422 int_parsing", r.status_code == 422 and r.json()["detail"][0]["type"] == "int_parsing" and r.json()["detail"][0]["loc"] == ["query", "limit"], r.text)
    r, _ = body(limit="5.5")
    check("L-log-17", "limit=5.5 → 422", r.status_code == 422, r.text)
    r, a = body(range="all", q="filler 120")
    check("L-log-18", "range=all ok; 'filler 120' only matches line 120", r.status_code == 200 and texts(a) == ["filler 120"] and a["range"] == "all", r.text[:200])
    r, _ = body(range="2h")
    check("L-log-19", "bad range → 400 Invalid time range", r.status_code == 400 and r.json() == {"detail": "Invalid time range"}, r.text)
    r, _ = body(range="2h", level="bad")
    check("L-log-20", "bad range checked before bad level", r.status_code == 400 and r.json() == {"detail": "Invalid time range"}, r.text)
    r, _ = body(level="info")
    check("L-log-21", "bad level → 400 Invalid level", r.status_code == 400 and r.json() == {"detail": "Invalid level"}, r.text)
    r = adm.get("/api/apps/-bad/logs")
    check("L-log-22", "bad container name → 400", r.status_code == 400 and r.json() == {"detail": "Invalid container name"}, r.text)
    r = adm.get("/api/apps/ampl-nope/logs")
    check("L-log-23", "unknown container → 404 App not found", r.status_code == 404 and r.json() == {"detail": "App not found"}, r.text)
    r = adm.get("/api/apps/%s/logs" % ("a" * 256))
    check("L-log-24", "name > 255 chars → 400", r.status_code == 400, r.text[:100])
    r = adm.get(f"/api/apps/{name}/logs", params={"q": "  "})
    check("L-log-25", "q echoed raw ('  '), whitespace-only = no filter", r.status_code == 200 and r.json()["q"] == "  " and r.json()["matched"] == js.get("matched"), r.text[:200])
    r = adm.get(f"/api/apps/{P}tty/logs")
    check("L-log-26", "TTY container: UTF-8 text intact", r.status_code == 200 and "tty \u00e9\u00e8 \u2713 done" in r.json()["text"], r.text[:300])
    r = srv.client().get(f"/api/apps/{name}/logs", headers={"Origin": ""})
    check("L-log-27", "not logged in → 401", r.status_code == 401, r.text)
    r = srv.client().get(f"/api/apps/{name}/logs", params={"limit": "x"})
    check("L-log-28", "not logged in + bad limit → 401 (auth before validation)", r.status_code == 401, r.text)

    # ---- download ----
    r = adm.get(f"/api/apps/{name}/logs/download")
    cd = r.headers.get("content-disposition", "")
    check("L-dl-01", "download → text/plain, attachment filename <name>-logs-24h-YYYYmmdd-HHMM.txt",
          r.status_code == 200 and r.headers.get("content-type") == "text/plain; charset=utf-8"
          and re.fullmatch(r'attachment; filename="ampl-log-logs-24h-\d{8}-\d{4}\.txt"', cd) is not None, f"{r.status_code} {cd}")
    dl = r.text.split("\n")
    check("L-dl-02", "first line = header; ANSI removed; \\r kept inside line (split on \\n only)",
          dl[0] == "# AppManager Pro — logs of ampl-log · range: 24h" and "\x1b" not in r.text
          and any(ln.endswith(" cr line\rafter cr") for ln in dl) and any(ln.endswith(" osc gone") for ln in dl) and r.text.endswith("\n"), repr(r.text[:300]))
    r = adm.get(f"/api/apps/{name}/logs/download", params={"level": "error", "q": "raise", "range": "1h"})
    dl = [ln for ln in r.text.split("\n") if ln]
    check("L-dl-03", "download with search + level: header lists both, only matching lines",
          dl[0] == "# AppManager Pro — logs of ampl-log · range: 1h · search: raise · level: error" and len(dl) == 2 and dl[1].endswith("    raise Foo"), repr(dl))
    r = adm.get("/api/audit")
    items = r.json().get("items") or r.json().get("entries") or []
    acts = [(i.get("action"), i.get("target"), i.get("detail")) for i in items if i.get("action") == "logs_download"]
    check("L-dl-04", "audit logs_download (target = name, detail = range)", ("logs_download", name, "24h") in acts and ("logs_download", name, "1h") in acts, str(acts)[:300])
    r = adm.get(f"/api/apps/{name}/logs/download", params={"range": "x"})
    check("L-dl-05", "download bad range → 400 (no audit)", r.status_code == 400 and r.json() == {"detail": "Invalid time range"}, r.text)
    r = adm.get("/api/apps/ampl-nope/logs/download")
    check("L-dl-06", "download unknown → 404", r.status_code == 404 and r.json() == {"detail": "App not found"}, r.text)

    # ---- /api/system/history ----
    now = int(time.time())
    srv.sql("DELETE FROM resource_samples")
    for ts, c, cpu, mem in ((now - 7200, "a", 1.5, 100), (now - 7200, "b", 2.25, 50), (now - 600, "a", 3.0, 200), (now - 600, "b", 0.0, 0),
                            (now - 100 * 3600, "a", 4.0, 4), (now - 200 * 3600, "a", 9.0, 9)):
        srv.sql("INSERT INTO resource_samples (ts, container, cpu_pct, mem_bytes) VALUES (?, ?, ?, ?)", (ts, c, cpu, mem))
    r = adm.get("/api/system/history", params={"container": "a", "hours": "1"})
    check("L-his-01", "container a, 1 hour → 1 point, float cpu (3.0), int mem",
          r.status_code == 200 and r.text == '{"container":"a","hours":1,"points":[{"ts":%d,"cpu_pct":3.0,"mem_bytes":200}]}' % (now - 600), r.text)
    r = adm.get("/api/system/history")
    check("L-his-02", "default 24 h totals: SUM per ts (float cpu, int mem)",
          r.text == '{"container":"","hours":24,"points":[{"ts":%d,"cpu_pct":3.75,"mem_bytes":150},{"ts":%d,"cpu_pct":3.0,"mem_bytes":200}]}' % (now - 7200, now - 600), r.text)
    r = adm.get("/api/system/history", params={"hours": "0"})
    check("L-his-03", "hours=0 → clamped to 1 but echoed 0", r.json().get("hours") == 0 and len(r.json().get("points", [])) == 1, r.text)
    r = adm.get("/api/system/history", params={"hours": "99999999999999999999", "container": "a"})
    check("L-his-04", "huge hours → clamped 168 (7 days), echoed exactly", r.text.startswith('{"container":"a","hours":99999999999999999999,') and len(r.json()["points"]) == 3, r.text)
    r = adm.get("/api/system/history", params={"hours": "x"})
    check("L-his-05", "hours=x → 422", r.status_code == 422 and r.json()["detail"][0]["loc"] == ["query", "hours"], r.text)
    r = adm.get("/api/system/history", params={"container": "zzz"})
    check("L-his-06", "unknown container → empty points", r.json() == {"container": "zzz", "hours": 24, "points": []}, r.text)

    # ---- /api/system/storage ----
    r = adm.get("/api/system/storage")
    st = r.json() if r.status_code == 200 else {}
    n_cont = len(dockerfix.sh("docker", "ps", "-aq").split())
    check("L-sto-01", "storage → keys + counts like `docker ps -a`", r.status_code == 200 and list(st) == [
        "total_reclaimable_bytes", "total_reclaimable", "images", "build_cache", "containers", "volumes"]
          and list(st["images"]) == ["total_count", "total_size", "dangling_count", "dangling_bytes", "dangling_size", "unused_count", "unused_bytes", "unused_size"]
          and st["containers"]["total_count"] == n_cont, r.text[:400])
    check("L-sto-02", "total = images unused + stopped + cache + volumes; sizes formatted 'x.xx MB' / 'n B'",
          st.get("total_reclaimable_bytes") == st["images"]["unused_bytes"] + st["containers"]["reclaimable_bytes"] + st["build_cache"]["reclaimable_bytes"]
          + st["volumes"]["reclaimable_bytes"] and re.fullmatch(r"\d+ B|\d+\.\d\d [KMGT]B", st["total_reclaimable"]) is not None, r.text[:300])

    # ---- WebSocket ----
    msgs, code = ws_collect(srv, f"/ws/logs/{name}", cookie, seconds=2.5)
    text = "".join(msgs)
    tl = [ln for ln in text.split("\n") if ln]
    check("L-ws-01", "/ws/logs: whole log (< 150 lines) with timestamps (\\r not a break here), stays open",
          code is None and len(tl) == js.get("scanned", 0) - 1 and all(re.match(r"^\d{4}-", ln) for ln in tl), f"{code} {len(tl)} {tl[-1:]!r}")
    msgs, code = ws_collect(srv, f"/ws/logs/{name}", "", seconds=2)
    check("L-ws-02", "/ws/logs without cookie → close 4401, no data", code == 4401 and msgs == [], f"{code} {msgs[:2]}")
    msgs, code = ws_collect(srv, f"/ws/logs/{name}", cookie, origin="http://evil.example", seconds=2)
    check("L-ws-03", "/ws/logs bad Origin → 4401", code == 4401 and msgs == [], f"{code}")
    msgs, code = ws_collect(srv, f"/ws/logs/{name}", cookie, origin=False, seconds=1.5)
    check("L-ws-04", "/ws/logs no Origin header (not a browser) → allowed", code is None and len(msgs) > 0, f"{code} {len(msgs)}")
    msgs, code = ws_collect(srv, "/ws/logs/ampl-nope", cookie, seconds=3)
    check("L-ws-05", "unknown container → '[AppManager Pro] Stream closed: …' then normal close",
          len(msgs) == 1 and msgs[0].startswith("\n[AppManager Pro] Stream closed: ") and msgs[0].endswith("\n") and code == 1000, f"{code} {msgs!r}")
    msgs, code = ws_collect(srv, f"/ws/logs/{P}short", cookie, seconds=8)
    check("L-ws-06", "container exits → stream ends, normal close 1000", code == 1000 and "short-lived" in "".join(msgs), f"{code} {msgs!r}")
    msgs, code = ws_collect(srv, f"/ws/logs/{P}tty", cookie, seconds=2)
    check("L-ws-07", "TTY container: UTF-8 characters intact in live stream", "tty \u00e9\u00e8 \u2713 done" in "".join(msgs), repr("".join(msgs))[:200], py_bug="FIX-12")
    msgs, code = ws_collect(srv, "/ws/task-manager", cookie, seconds=7)
    snap = json.loads(msgs[0]) if msgs else {}
    rows = {t["name"]: t for t in snap.get("tasks", [])}
    lg, sh_ = rows.get(name, {}), rows.get(P + "short", {})
    check("L-ws-08", "/ws/task-manager: host + tasks, keys in Python order, ≥ 2 frames in 7 s",
          code is None and len(msgs) >= 2 and list(snap) == ["host", "tasks"] and list(snap["host"]) == [
              "cpus", "mem_total", "mem_total_text", "containers_cpu_pct", "containers_mem_bytes", "containers_mem_text", "containers_mem_pct", "running", "total"]
          and list(lg) == ["id", "name", "title", "icon", "is_self", "status", "cpu_pct", "mem_bytes", "mem_limit", "mem_pct", "mem_text",
                           "net_rx", "net_tx", "net_rx_text", "net_tx_text", "blk_read", "blk_write", "pids"], f"{code} {len(msgs)} {str(snap)[:300]}")
    check("L-ws-09", "running container: float cpu/mem_pct, int bytes, pids ≥ 1, mem text; stopped: zeros",
          lg.get("status") == "running" and isinstance(lg.get("cpu_pct"), float) and isinstance(lg.get("mem_pct"), float)
          and isinstance(lg.get("mem_bytes"), int) and lg.get("mem_bytes", 0) > 0 and lg.get("pids", 0) >= 1 and lg.get("title") == name
          and re.fullmatch(r"\d+ B|\d+\.\d [KMGT]B", lg.get("mem_text", "")) is not None
          and (sh_ == {} or sh_.get("status") != "running" and sh_.get("mem_text") == "0 MB" and sh_.get("cpu_pct") == 0.0),
          f"{lg} {sh_}")
    check("L-ws-10", "host totals: running / total = docker ps counts, cpus ≥ 1", snap.get("host", {}).get("total") == len(dockerfix.sh("docker", "ps", "-aq").split())
          and snap["host"]["running"] == len(dockerfix.sh("docker", "ps", "-q").split()) and snap["host"]["cpus"] >= 1, str(snap.get("host")))
    msgs, code = ws_collect(srv, "/ws/task-manager", "", seconds=2)
    check("L-ws-11", "/ws/task-manager without cookie → 4401", code == 4401 and msgs == [], f"{code}")
    # viewer: cả hai WebSocket đều cho mọi vai trò (users._WS_ALL)
    adm.post("/api/users", json={"username": "viewer1", "password": PW, "role": "viewer", "new": True})
    v = srv.client()
    v.post("/api/auth/login", json={"username": "viewer1", "password": PW})
    msgs, code = ws_collect(srv, "/ws/task-manager", v.cookies.get("amp_session") or "", seconds=5)
    check("L-ws-12", "viewer can open /ws/task-manager", code is None and len(msgs) >= 1, f"{code}")
    r = adm.get(f"/ws/logs/{name}")
    check("L-ws-13", "plain GET (no upgrade) on /ws/logs/x → 404 Not Found", r.status_code == 404 and r.json() == {"detail": "Not Found"}, r.text)
    r = adm.post("/ws/task-manager")
    check("L-ws-14", "POST /ws/task-manager → 404 (WebSocket routes are not HTTP routes)", r.status_code == 404, r.text)
finally:
    srv.destroy()
    teardown_containers()
summary()
