"""Sửa compose: kiểm tra nhanh rồi theo dõi nền, healthcheck chậm, tiến trình (bộ 51).
Chạy từ gốc repo: APP_DATA_DIR=... APPDATA_DIR=... python -u tests/docker/t_compose_watch.py  (cần Docker thật)."""
import asyncio, os, sys, subprocess, time
sys.path.insert(0, ".")
from app.core.database import init_db, set_setting, get_connection
init_db(); set_setting("health_wait_seconds", "25")
from app.core import compose_manager as cm
from app.core.compose_snapshot import get_good

cm.WATCH_TOTAL_SECONDS = 30  # rút ngắn cho test (thật: 120)
M = "mirror.gcr.io/library"; A = os.environ["APPDATA_DIR"]; R = []
NAME = "cwatch"; D = f"{A}/{NAME}"; F = f"{D}/docker-compose.yml"


def sh(x): return subprocess.run(x, shell=True, capture_output=True, text=True)
def out(x): return sh(x).stdout.strip()
def check(n, c, d=""):
    R.append(bool(c)); print(("PASS" if c else "FAIL"), n, ("" if c else f":: {str(d)[:600]}"), flush=True)
def cid(): return out(f"docker inspect -f '{{{{.Id}}}}' {NAME}")
def state(): return out(f"docker inspect -f '{{{{.State.Status}}}}' {NAME}")


def compose(cmd='["sleep", "3600"]', extra="", env="1"):
    return f"""services:
  app:
    image: {M}/busybox:1.36
    container_name: {NAME}
    restart: unless-stopped
    init: true
    command: {cmd}
    environment:
      V: "{env}"
{extra}"""


def history():
    c = get_connection()
    try:
        return [tuple(r) for r in c.execute(
            "SELECT status, mode, message FROM update_history WHERE container_name=? ORDER BY id", (NAME,)).fetchall()]
    finally:
        c.close()


async def apply(text, watch_progress=False):
    seen = []
    task = asyncio.create_task(cm.save_and_apply_compose(NAME, text))
    while not task.done():
        st = cm.apply_status(NAME)
        if st.get("phase"):
            seen.append((st.get("phase"), st.get("waited"), st.get("total"), st.get("hc")))
        await asyncio.sleep(0.5)
    return task.result(), seen


async def wait_phase(phases, limit=90):
    t = time.time()
    while time.time() - t < limit:
        st = cm.apply_status(NAME)
        if st.get("phase") in phases:
            return st
        await asyncio.sleep(1)
    return cm.apply_status(NAME)


async def main():
    sh(f"docker rm -f {NAME}"); os.makedirs(D, exist_ok=True)
    open(F, "w").write(compose())
    r = sh(f"cd {D} && docker compose up -d")
    check("W0 test app started", r.returncode == 0 and state() == "running", r.stderr)

    # W1: không đổi gì cho app -> xong ngay, không theo dõi
    t = time.time(); res, _ = await apply("# chỉ thêm chú thích\n" + open(F).read())
    check("W1 unchanged container: ok in < 3s, no background watch", res.get("ok") and time.time() - t < 3 and not res.get("watching"),
          (res, time.time() - t))

    # W2: đổi biến môi trường, app chạy tốt -> báo xong sau ~10 s, theo dõi nền phần còn lại
    id0 = cid(); t = time.time()
    res, seen = await apply(compose(env="2"))
    dt = time.time() - t
    check("W2 changed env: ok after the quick check (~10s, not 25s)", res.get("ok") and 9 <= dt < 15, (res.get("error"), dt))
    check("W2 container recreated", cid() != id0)
    check("W2 response says it keeps watching (~20s left of 30)", 12 <= (res.get("watching") or 0) <= 21, res.get("watching"))
    checks = [s for s in seen if s[0] == "check"]
    check("W2 progress reported during the quick check (waited / total=10)", checks and checks[-1][2] == 10 and checks[-1][1] >= 6, seen[-5:])
    st = cm.apply_status(NAME)
    check("W2 status = watch with remaining seconds", st.get("phase") == "watch" and 0 < st.get("remaining", 0) <= 21, st)
    good_before = get_good(NAME, F)
    check("W2 'last good compose' NOT updated before the watch ends", 'V: "2"' not in (good_before or ""), good_before)
    st = await wait_phase(("ok", "rolled_back", "failed"))
    check("W2 watch ends ok", st.get("phase") == "ok", st)
    check("W2 'last good compose' updated after the watch", 'V: "2"' in (get_good(NAME, F) or ""))

    # W3: app chạy được 15 s rồi sập (lỗi muộn) -> lưu báo ok, theo dõi nền phát hiện -> trả compose cũ
    good = open(F).read(); id1 = cid()
    res, _ = await apply(compose(cmd='["sh", "-c", "sleep 15; exit 3"]', env="3"))
    check("W3 late crash: save still reports ok after the quick check", res.get("ok") and res.get("watching"), res)
    st = await wait_phase(("rolled_back", "failed", "ok"), 120)
    check("W3 background watch detects the crash and rolls back", st.get("phase") == "rolled_back", st)
    check("W3 docker-compose.yml restored to the last good one", open(F).read() == good)
    time.sleep(2)
    check("W3 app running again with the previous settings", state() == "running" and 'V=2' in out(f"docker inspect -f '{{{{.Config.Env}}}}' {NAME}") and cid() != id1)
    h = history()
    check("W3 History has a 'rolled_back' config entry (-> notification)", h and h[-1][0] == "rolled_back" and h[-1][1] == "config", h)
    check("W3 status carries diagnostics logs", "exit" in (st.get("logs") or "").lower(), st.get("logs"))

    # W4: sập ngay -> lỗi ngay ở bước kiểm tra nhanh (như trước)
    good = open(F).read()
    res, _ = await apply(compose(cmd='["sh", "-c", "exit 4"]', env="4"))
    check("W4 immediate crash: save fails, previous compose restored", not res.get("ok") and open(F).read() == good, res.get("error"))
    check("W4 status = failed (no background watch)", cm.apply_status(NAME).get("phase") == "failed" and NAME not in cm._WATCH_TASKS)

    # W5: healthcheck khởi động chậm (healthy sau ~14 s) -> chờ tới healthy, không dừng ở 10 s
    hc = """    healthcheck:
      test: ["CMD", "test", "-f", "/tmp/ok"]
      interval: 2s
      retries: 3
      start_period: 20s
"""
    t = time.time()
    res, seen = await apply(compose(cmd='["sh", "-c", "sleep 14; touch /tmp/ok; sleep 3600"]', extra=hc, env="5"), True)
    dt = time.time() - t
    check("W5 slow healthcheck: waits until healthy (> 12s), ok", res.get("ok") and dt > 12, (res.get("error"), dt))
    check("W5 progress shows 'waiting for healthcheck' with a longer limit", any(s[3] and (s[2] or 0) > 10 for s in seen), seen[-4:])
    check("W5 healthy reported", "Healthcheck is healthy" in (res.get("logs") or ""), res.get("logs"))
    await wait_phase(("ok", "rolled_back", "failed"))

    # W6: healthcheck luôn hỏng -> unhealthy -> trả compose cũ
    good = open(F).read()
    bad = hc.replace('"test", "-f", "/tmp/ok"', '"false"').replace("start_period: 20s", "start_period: 0s")
    res, _ = await apply(compose(extra=bad, env="6"))
    check("W6 failing healthcheck: save fails, previous compose restored", not res.get("ok") and "unhealthy" in (res.get("error") or "") and open(F).read() == good, res.get("error"))

    # W7: sửa lần nữa khi đang theo dõi -> lần theo dõi cũ bị huỷ, lần mới thay thế
    res1, _ = await apply(compose(env="7"))
    t1 = cm._WATCH_TASKS.get(NAME)
    res2, _ = await apply(compose(env="8"))
    await asyncio.sleep(0.3)
    check("W7 second save while watching: previous watch cancelled, new one running",
          res1.get("watching") and res2.get("watching") and t1 is not None and t1.done() and cm._WATCH_TASKS.get(NAME) not in (None, t1))
    # W8: container bị tạo lại bởi việc khác trong lúc theo dõi -> thôi theo dõi, không trả compose
    sh(f"cd {D} && docker compose up -d --force-recreate")
    st = await wait_phase(("", "ok", "rolled_back", "failed"), 15)
    check("W8 recreated by something else: watch stops quietly, compose kept", st.get("phase") == "" and 'V: "8"' in open(F).read(), st)

    sh(f"docker rm -f {NAME}")
    print("SUMMARY", sum(R), "/", len(R))


asyncio.run(main())
