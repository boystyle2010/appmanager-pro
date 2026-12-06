"""Tiến trình của việc cập nhật (jobs.py `progress`: bước + phần trăm, cho thanh tiến trình của Home OS):
sao lưu → tải image → tạo lại → kiểm tra sức khoẻ (theo thời gian) → quay về bản cũ / xong; phần trăm chỉ tăng."""
import asyncio, os, sys
sys.path.insert(0, os.getcwd())
from app.core import jobs  # noqa: E402

R = []
def check(n, cond, d=""):
    R.append(bool(cond)); print(("PASS" if cond else "FAIL"), n, ("" if cond else f":: {d}"), flush=True)

async def run(steps, ok=True):
    seen = []
    async def runner(log):
        for text, wait in steps:
            await log(text)
            await asyncio.sleep(wait)
            seen.append(jobs.get(job["id"], log=False)["progress"])
        return {"ok": ok, "error": "" if ok else "Update failed (exited); rolled back to 1.0"}
    job = jobs.start("update", "x", "t", runner)
    while jobs.get(job["id"])["status"] == "running":
        await asyncio.sleep(0.05)
    return seen, jobs.get(job["id"], log=False)

async def main():
    seen, final = await run([
        ("==> Updating X (x)\n", 0.01),
        ("==> Backing up image + docker-compose.yml and config files (/DATA)...\n==> Backup ok — archive 1 MB\n", 0.01),
        ("$ docker compose pull\n a Pull complete\n b Pull complete\n", 0.01),
        ("\n$ docker compose up -d\n", 0.01),
        ("\n==> Checking the new container for 1s...\n", 0.6),
        ("==> Refreshing update status...\n", 0.01),
    ])
    stages = [p["stage"] for p in seen]
    check("stages in order", stages == ["start", "backup", "pull", "recreate", "health", "finish"], stages)
    pcts = [p["percent"] for p in seen]
    check("percent only grows", pcts == sorted(pcts) and pcts[-1] == 97, pcts)
    check("health is timed", 78 <= seen[4]["percent"] <= 94, seen[4])
    check("done = 100", final["progress"] == {"stage": "done", "percent": 100}, final)
    check("no private fields", not any(k.startswith("_") for k in final), list(final))
    seen, final = await run([("$ docker compose up -d\n==> Checking the new container for 30s...\n", 0.01),
                             ("\n==> New version is unhealthy. Rolling back to the previous version (app data is kept)...\n", 0.01)], ok=False)
    check("rollback stage", seen[-1]["stage"] == "rollback" and final["progress"]["stage"] == "rollback" and final["status"] == "failed", (seen, final))
    _, final = await run([("$ docker compose pull\n", 0.01)], ok=False)
    check("failed stage", final["progress"]["stage"] == "failed", final)
    check("update-all has no progress", "progress" not in jobs._public({"kind": "update-all", "status": "running", "log": "", "id": "1"}))

asyncio.run(main())
print(f"SUMMARY {sum(R)} / {len(R)}")
sys.exit(0 if all(R) else 1)
