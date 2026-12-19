"""X — danh sách app trên Docker THẬT (bước 2.1): hai bản chạy CÙNG LÚC trên cùng thư mục dữ liệu + cùng Docker,
/api/apps, /api/backups, /api/health GIỐNG HỆT từng byte (chỉ bỏ `uptime` — phụ thuộc giây gọi). Cần Docker
(không có → bỏ qua) + AMP_PY + AMP_GO."""
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import dockerfix  # noqa: E402
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"


def norm(text: str):
    js = json.loads(text)
    for a in js.get("apps") or []:
        a.pop("uptime", None)
    return js


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()
fx = dockerfix.setup()
try:
    py = Server("python", **fx["env"])
    c = py.client()
    c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
    dockerfix.seed_db(py)
    go = Server("go", data=py.data, **fx["env"])
    cg = go.client()
    cg.cookies.set("amp_session", c.cookies.get("amp_session"))
    dockerfix.add_amp_old()
    tok = c.post("/api/tokens", json={"name": "t", "scope": "read"}).json()["token"]
    for code, path in (("X-app-01", "/api/apps"), ("X-app-02", "/api/backups")):
        rp, rg = c.get(path), cg.get(path)
        a, b = norm(rp.text), norm(rg.text)
        diff = ""
        if a != b:
            pa = {x["name"]: x for x in a.get("apps", [])} if "apps" in a else {}
            pb = {x["name"]: x for x in b.get("apps", [])} if "apps" in b else {}
            for n in sorted(set(pa) | set(pb)):
                for k in sorted(set(pa.get(n, {})) | set(pb.get(n, {}))):
                    if pa.get(n, {}).get(k) != pb.get(n, {}).get(k):
                        diff += f"\n   {n}.{k}: python={pa.get(n, {}).get(k)!r} go={pb.get(n, {}).get(k)!r}"
            for k in a:
                if k != "apps" and a.get(k) != b.get(k):
                    diff += f"\n   {k}: python={a.get(k)!r} go={b.get(k)!r}"
            if [x["name"] for x in a.get("apps", [])] != [x["name"] for x in b.get("apps", [])]:
                diff += f"\n   order: {[x['name'] for x in a.get('apps', [])]} vs {[x['name'] for x in b.get('apps', [])]}"
        same_bytes = json.dumps(a, ensure_ascii=False, separators=(",", ":")) == json.dumps(b, ensure_ascii=False, separators=(",", ":"))
        check(code, f"{path} identical (key order too)", rp.status_code == rg.status_code == 200 and a == b and same_bytes and list(a) == list(b), diff or rg.text[:200])
    hp = py.client(headers={"Authorization": f"Bearer {tok}"}).get("/api/health").json()
    hg = go.client(headers={"Authorization": f"Bearer {tok}"}).get("/api/health").json()
    fixed = dict(hp, updates=hg.get("updates"), last_checked=hg.get("last_checked"),
                 apps=dict(hp.get("apps") or {}, updates=(hg.get("apps") or {}).get("updates")))
    check("X-app-03", "/api/health identical except updates / last_checked (FIX-11)", fixed == hg and list(hp) == list(hg), f"{hp} / {hg}")
    check("X-app-03b", "Go /api/health lists apps with an update (FIX-11)", hg.get("updates") == ["ampt-run1"] and hp.get("updates") == [], f"{hg.get('updates')} / {hp.get('updates')}")
    py.stop(); go.stop()
finally:
    dockerfix.teardown(fx["base"])
summary()
