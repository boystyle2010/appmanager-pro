"""N — kiểm tra bản mới qua registry / Docker Hub / GitHub (bước 2.2 + 2.3), Docker THẬT + "internet giả" (fakenet.py).

Hai bản (Python, Go) chạy cùng lúc trên 2 thư mục dữ liệu riêng, cùng Docker, cùng `HTTPS_PROXY` tới internet giả.
Mỗi thao tác chạy lần lượt Python rồi Go: so câu trả lời (bỏ giờ kiểm tra / uptime) VÀ danh sách request gửi ra ngoài
(method, host, đường dẫn, có Authorization / If-None-Match) — hai bản phải gọi ra ngoài GIỐNG NHAU (HEAD trước, dùng
bộ đệm, tạm dừng khi 429…). Thêm các kiểm tra giá trị mong đợi (bản Python đúng thì bản Go cũng đúng).
Cần Docker + image mirror (như dockerfix.py) + lệnh openssl + AMP_PY + AMP_GO."""
import json
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import dockerfix  # noqa: E402
import fakenet as fnet  # noqa: E402
from lib import Server, check, summary  # noqa: E402

PW = "Cross-Passw0rd!"
M = dockerfix.M
sh = dockerfix.sh
PREFIX = "ampn-"


def img(ref: str) -> dict:
    d = json.loads(sh("docker", "image", "inspect", ref))[0]
    return {"id": d["Id"], "digests": [x.split("@", 1)[1] for x in d.get("RepoDigests") or []]}


def teardown():
    left = [n for n in sh("docker", "ps", "-a", "--format", "{{.Names}}").splitlines() if n.startswith(PREFIX)]
    if left:
        sh("docker", "rm", "-f", *left, check=False)
    # bỏ tag giả gắn lên image mirror (để lại thì phiên bản đọc từ tag image của các bộ test khác bị đổi)
    tags = [ref for _local, ref, _lab in APPS.values()]
    sh("docker", "rmi", *tags, check=False)


if not dockerfix.docker_ok():
    print("skip: Docker not available")
    summary()

# ------------------------------------------------------------------ image + container mẫu
NG26, NG27, REDIS, BB, BB136 = (f"{M}/nginx:1.26-alpine", f"{M}/nginx:1.27-alpine", f"{M}/redis:7.2-alpine",
                                f"{M}/busybox:latest", f"{M}/busybox:1.36")
APPS = {  # tên → (image local, tag gắn cho container, nhãn thêm)
    "same": (BB, "ampt/same:latest", {}),
    "new": (NG27, "ampt/newbuild:latest", {}),
    "pinned": (NG26, "ampt/pinned:1.2.3", {}),
    "ghcr": (REDIS, "ghcr.io/ampt/tool:latest", {}),
    "priv": (BB136, "reg.test/team/app:1.0.0", {}),
    "cfg": (REDIS, "ampt/cfgsame:latest", {}),
    "lim": (BB, "quay.io/ampt/lim:latest", {}),
    "files": (NG26, "ampt/files:latest", {"org.opencontainers.image.source": "https://github.com/ampt/files"}),
    "beta": (NG27, "ampt/beta:2.0.0-beta.1", {"org.opencontainers.image.source": "https://github.com/ampt/beta"}),
}
teardown()
info = {}
for key, (local, ref, labels) in APPS.items():
    sh("docker", "tag", local, ref)
    lab = []
    for k, v in labels.items():
        lab += ["--label", f"{k}={v}"]
    sh("docker", "create", "--name", PREFIX + key, *lab, ref, "true")
    info[key] = img(local)

# ------------------------------------------------------------------ internet giả
net = fnet.FakeNet()
hubreg = fnet.FakeRegistry(net, "registry-1.docker.io", realm="https://auth.docker.io/token", service="registry.docker.io")
hub = fnet.FakeHub(net, hubreg)
ghcr = fnet.FakeRegistry(net, "ghcr.io", realm="https://ghcr.io/token", service="ghcr.io")
priv = fnet.FakeRegistry(net, "reg.test", auth="basic", users={"tester": "s3cret"})
quay = fnet.FakeRegistry(net, "quay.io", realm="https://quay.io/v2/auth", service="quay.io")
gh = fnet.FakeGitHub(net)

# same: latest = bản local (không có bản mới); tag 1.37.0 cùng digest → biết phiên bản thật
hubreg.push("ampt/same", "latest", digest=info["same"]["digests"][0], updated="2026-11-05T00:00:00")
hubreg.alias("ampt/same", "1.37.0", "latest")
# new: latest = bản mới (nhãn 2.0.0); dev mới hơn (kênh thử nghiệm); 1.9.0 cũ
hubreg.push("ampt/newbuild", "1.9.0", labels={"org.opencontainers.image.version": "1.9.0"}, updated="2026-10-01T00:00:00")
hubreg.push("ampt/newbuild", "latest", labels={"org.opencontainers.image.version": "2.0.0"}, updated="2026-11-01T00:00:00")
hubreg.alias("ampt/newbuild", "2.0.0", "latest")
hubreg.push("ampt/newbuild", "dev", labels={"org.opencontainers.image.version": "2.1.0-dev"}, updated="2026-11-10T00:00:00")
hubreg.push("ampt/newbuild", "beta", labels={}, updated="2026-09-10T00:00:00")  # beta bỏ quên (cũ hơn latest)
# pinned: 1.2.3 = local; 1.2.4, 1.3.0 (= latest), 2.0.0 (major mới — không đề xuất), 1.4.0-beta.1
hubreg.push("ampt/pinned", "1.2.3", digest=info["pinned"]["digests"][0], updated="2026-09-01T00:00:00")
hubreg.push("ampt/pinned", "1.2.4", updated="2026-10-01T00:00:00")
hubreg.push("ampt/pinned", "1.3.0", updated="2026-10-15T00:00:00")
hubreg.alias("ampt/pinned", "latest", "1.3.0")
hubreg.push("ampt/pinned", "2.0.0", updated="2026-11-01T00:00:00")
hubreg.push("ampt/pinned", "1.4.0-beta.1", updated="2026-11-02T00:00:00")
hubreg.alias("ampt/pinned", "beta", "1.4.0-beta.1", updated="2026-11-02T00:00:00")
hubreg.push("ampt/pinned", "1.3.0-alpine", updated="2026-10-15T00:00:00")
# cfg: digest khác nhưng config = image ID local → không phải bản mới
hubreg.push("ampt/cfgsame", "latest", config_digest=info["cfg"]["id"], updated="2026-11-01T00:00:00")
# files: không có bản mới; changelog từ CHANGELOG.md (dạng dòng phiên bản)
hubreg.push("ampt/files", "latest", digest=info["files"]["digests"][0])
gh.repo("ampt/files")["files"]["CHANGELOG.md"] = ("5.0.1\nFix crash\n- Faster start\n\n5.0.0\nNew UI\n\n4.9.0\nOld\n\n"
                                                  "4.8.0\nOlder\n")
# beta: đang ở 2.0.0-beta.1, đã có 2.0.0-beta.2 + bản ổn định 1.9.9
hubreg.push("ampt/beta", "2.0.0-beta.1", digest=info["beta"]["digests"][0], updated="2026-10-01T00:00:00")
hubreg.push("ampt/beta", "2.0.0-beta.2", updated="2026-11-01T00:00:00")
hubreg.push("ampt/beta", "1.9.9", updated="2026-10-20T00:00:00")
hubreg.alias("ampt/beta", "latest", "1.9.9")
gh.repo("ampt/beta")
gh.release("ampt/beta", "v1.9.9", "Stable 1.9.9 notes")
gh.release("ampt/beta", "v2.0.0-beta.2", "## Beta 2\n- new engine", prerelease=True)
# ghcr: bản mới, GitHub release có phần checksum (phải bị bỏ)
ghcr.push("ampt/tool", "latest", updated="2026-11-01T00:00:00")
ghcr.push("ampt/tool", "edge", labels={"org.opencontainers.image.version": "3.2.0-rc1"})
gh.repo("ampt/tool")
gh.release("ampt/tool", "v3.1.0", "## What's new\n- Faster sync\r\n\r\n## SHA256 Checksums\r\n"
           + "a" * 64 + "  tool-linux-amd64.tar.gz\n" + "b" * 64 + "  tool-linux-arm64.tar.gz\n")
# priv: registry riêng Basic; 1.0.1 mới
priv.push("team/app", "1.0.0", digest=info["priv"]["digests"][0])
priv.push("team/app", "1.0.1")
# lim: quay.io trả 429
quay.push("ampt/lim", "latest")
net.override(lambda r: r.host == "quay.io", fnet.resp(429, {"error": "slow down"}, {"Retry-After": "600"}))

VOLATILE = {"checked_at", "uptime", "first_seen"}


def norm(v):
    if isinstance(v, dict):
        return {k: norm(x) for k, x in v.items() if k not in VOLATILE}
    if isinstance(v, list):
        return [norm(x) for x in v]
    return v


def reqs(log, sort=False):
    out = [(x["method"], x["host"], x["target"], bool(x["auth"]), bool(x["inm"])) for x in log]
    return sorted(out) if sort else out


def wait_quiet(srv_client):
    """Bản Python tự kiểm tra tất cả lúc khởi động (bộ đệm trống) — đợi xong rồi xoá kết quả để 2 bản bắt đầu như nhau."""
    for _ in range(120):
        n = net.mark()
        time.sleep(1.0)
        if net.mark() == n and not srv_client.get("/api/apps").json().get("checking_updates"):
            return


env = {**net.env(), "TZ": "UTC"}
py = go = None
try:
    py = Server("python", **env)
    go = Server("go", **env)
    cp, cg = py.client(), go.client()
    for c in (cp, cg):
        r = c.post("/api/auth/setup", json={"username": "boss", "password": PW, "confirm_password": PW})
        assert r.status_code == 200, r.text
    wait_quiet(cp)
    for s, c in ((py, cp), (go, cg)):
        s.sql("DELETE FROM update_cache")
        c.post("/api/system/api-cache/clear")
        c.post("/api/system/api-status/resume", json={"source": "quay"})
    net.clear_overrides()
    net.override(lambda r: r.host == "quay.io", fnet.resp(429, {"error": "slow down"}, {"Retry-After": "600"}))

    def both(code, desc, fn, sort=False, expect=None):
        """fn(client) → httpx.Response; so câu trả lời + request ra ngoài của 2 bản; expect(js python) → bool."""
        m = net.mark()
        rp = fn(cp)
        lp = net.since(m)
        m = net.mark()
        rg = fn(cg)
        lg = net.since(m)
        a = norm(rp.json()) if rp.headers.get("content-type", "").startswith("application/json") else rp.text
        b = norm(rg.json()) if rg.headers.get("content-type", "").startswith("application/json") else rg.text
        same = rp.status_code == rg.status_code and a == b
        check(code, desc + " — same response", same, f"\n  python {rp.status_code} {json.dumps(a)[:1500]}\n  go     {rg.status_code} {json.dumps(b)[:1500]}")
        ra, rb = reqs(lp, sort), reqs(lg, sort)
        if sort:  # song song: lần trùng nhau có thể trúng bộ đệm hay không tuỳ thời điểm → so tập hợp
            ra, rb = sorted(set(ra)), sorted(set(rb))
        if sort:
            from collections import Counter
            ca, cb = Counter(ra), Counter(rb)
            detail = f"\n  only python: {list((ca - cb).elements())}\n  only go: {list((cb - ca).elements())}"
        else:
            detail = "\n  python " + "\n         ".join(map(str, ra)) + "\n  go     " + "\n         ".join(map(str, rb))
        check(code + "r", desc + " — same outgoing requests", ra == rb, detail)
        if expect is not None:
            ok = False
            try:
                ok = bool(expect(rp.json()))
            except Exception as exc:  # noqa: BLE001
                ok, a = False, f"{exc!r} {a}"
            check(code + "e", desc + " — expected values (python)", ok, json.dumps(a)[:1500])
        return rp, rg

    chk = lambda n: (lambda c: c.post(f"/api/apps/{PREFIX}{n}/check"))  # noqa: E731
    app = lambda js: js["app"]  # noqa: E731
    both("N-chk-01", "same: digest unchanged (HEAD only), real version from Docker Hub tag", chk("same"),
         expect=lambda js: not js["has_update"] and app(js)["version"] in ("latest", "1.37.0"))
    both("N-chk-02", "new: new build, version from OCI label, dev channel offered, old beta hidden", chk("new"),
         expect=lambda js: js["has_update"] and app(js)["remote_version"] == "2.0.0"
         and [c["tag"] for c in app(js)["channels"]] == ["latest", "dev"])
    both("N-chk-03", "pinned 1.2.3: newest same-major tag 1.3.0 (not 2.0.0 / beta / -alpine)", chk("pinned"),
         expect=lambda js: js["has_update"] and app(js)["remote_version"] == "1.3.0"
         and [c["tag"] for c in app(js)["channels"]] == ["1.3.0", "1.4.0-beta.1"])
    both("N-chk-04", "ghcr: bearer token, changelog from GitHub release without the checksum list", chk("ghcr"),
         expect=lambda js: js["has_update"] and app(js)["remote_version"] == "v3.1.0")
    both("N-chk-05", "private registry without login: Basic challenge → error", chk("priv"),
         expect=lambda js: "401" in js["error"])
    both("N-chk-06", "config digest equals local image ID → no false update", chk("cfg"),
         expect=lambda js: not js["has_update"])
    both("N-chk-07", "quay.io 429 → paused, error says until when", chk("lim"),
         expect=lambda js: "Quay.io rate limit reached — paused until" in js["error"])
    both("N-chk-08", "quay.io paused: no request at all, same error", chk("lim"),
         expect=lambda js: "paused until" in js["error"])
    both("N-chk-09", "files: CHANGELOG.md summarised (3 newest versions)", lambda c: c.get(f"/api/apps/{PREFIX}files/details"),
         expect=lambda js: js["changelog"].startswith("### 5.0.1") and "4.8.0" not in js["changelog"])
    both("N-chk-10", "beta 2.0.0-beta.1: newer beta 2.0.0-beta.2 + prerelease notes", chk("beta"),
         expect=lambda js: app(js)["remote_version"] == "2.0.0-beta.2")
    both("N-det-01", "details of ghcr app: changelog stripped of hashes", lambda c: c.get(f"/api/apps/{PREFIX}ghcr/details"),
         expect=lambda js: "Faster sync" in js["changelog"] and "a" * 64 not in js["changelog"])
    both("N-det-02", "details of beta app: prerelease changelog", lambda c: c.get(f"/api/apps/{PREFIX}beta/details"),
         expect=lambda js: "new engine" in js["changelog"])
    both("N-det-03", "details refresh=true re-checks", lambda c: c.get(f"/api/apps/{PREFIX}same/details?refresh=true"))
    both("N-det-04", "details: unknown app → 404", lambda c: c.get("/api/apps/nope/details"))
    both("N-det-05", "details: refresh=maybe → 422", lambda c: c.get(f"/api/apps/{PREFIX}same/details?refresh=maybe"))

    # cùng thao tác lần 2: bộ đệm (tag Docker Hub, token, release GitHub dùng ETag)
    both("N-cache-01", "second check of new uses the cache (fewer requests)", chk("new"))
    both("N-cache-02", "second check of ghcr: GitHub ETag → 304", chk("ghcr"))

    # tài khoản registry riêng
    bad = {"registry": "reg.test", "username": "tester", "token": "wrong"}
    both("N-login-01", "registry login with a wrong token → 400", lambda c: c.post("/api/system/registry-logins", json=bad),
         expect=lambda js: js["detail"] == "Wrong username or token")
    both("N-login-02", "registry login with missing token → 400",
         lambda c: c.post("/api/system/registry-logins", json={"registry": "reg.test", "username": "x"}))
    both("N-login-03", "registry login body without registry → 422",
         lambda c: c.post("/api/system/registry-logins", json={"username": "x"}))
    good = {"registry": "reg.test", "username": "tester", "token": "s3cret"}
    both("N-login-04", "registry login OK", lambda c: c.post("/api/system/registry-logins", json=good),
         expect=lambda js: js["message"] == "Login OK")
    for s in (py, go):
        cfgf = Path(s.data) / "docker-config" / "config.json"
        check("N-login-05" + s.impl[0], f"{s.impl}: docker-config/config.json has the login",
              cfgf.is_file() and "reg.test" in json.loads(cfgf.read_text())["auths"])
    both("N-chk-11", "private registry with saved login: update 1.0.1 found", chk("priv"),
         expect=lambda js: js["has_update"] and app(js)["remote_version"] == "1.0.1")
    def stat(c):
        js = c.get("/api/system/api-status").json()
        src = {x["source"]: (x["label"], bool(x["blocked_until"]), x["authenticated"]) for x in js["sources"]}
        return src, js["logins"]
    sp, sg = stat(cp), stat(cg)
    check("N-stat-01", "api-status: same sources / paused / logins (no token in the answer)", sp == sg and
          sp[1] == [{"registry": "reg.test", "username": "tester"}] and sp[0].get("quay.io", ("", False))[1] is False
          and sp[0]["quay"][1], f"py={sp}\n  go={sg}")
    both("N-login-06", "delete login", lambda c: c.post("/api/system/registry-logins/delete", json={"registry": "reg.test"}))
    for s in (py, go):
        check("N-login-07" + s.impl[0], f"{s.impl}: docker-config/config.json removed",
              not (Path(s.data) / "docker-config" / "config.json").exists())
    both("N-stat-02", "resume quay", lambda c: c.post("/api/system/api-status/resume", json={"source": "quay"}))

    # phiên bản / tag
    both("N-ver-01", "versions of pinned app (channel + newest stable)", lambda c: c.get(f"/api/apps/{PREFIX}pinned/versions"),
         expect=lambda js: [t["tag"] for t in js["tags"]][:4] == ["latest", "2.0.0", "1.3.0", "1.2.4"])
    both("N-ver-02", "versions of unknown app → 404", lambda c: c.get("/api/apps/nope/versions"))
    both("N-img-01", "image-tags for a pinned image", lambda c: c.get("/api/image-tags", params={"image": "ampt/pinned:1.2.3"}))
    both("N-img-02", "image-tags for a channel image", lambda c: c.get("/api/image-tags", params={"image": "ampt/newbuild:latest"}))
    both("N-img-03", "image-tags: whitespace → 400", lambda c: c.get("/api/image-tags", params={"image": "a b"}))
    both("N-img-04", "image-tags: variable → 400", lambda c: c.get("/api/image-tags", params={"image": "x:${TAG}"}))
    both("N-img-05", "image-tags: missing → 422", lambda c: c.get("/api/image-tags"))
    both("N-img-06", "image-tags for ghcr (tags/list)", lambda c: c.get("/api/image-tags", params={"image": "ghcr.io/ampt/tool:latest"}))
    both("N-prev-01", "channel-preview of dev channel", lambda c: c.get(f"/api/apps/{PREFIX}new/channel-preview", params={"tag": "dev"}))
    both("N-prev-02", "channel-preview of a listed version", lambda c: c.get(f"/api/apps/{PREFIX}pinned/channel-preview", params={"tag": "1.2.4"}))
    both("N-prev-03", "channel-preview of a tag that is not offered → 400",
         lambda c: c.get(f"/api/apps/{PREFIX}pinned/channel-preview", params={"tag": "9.9.9"}))
    both("N-prev-04", "channel-preview without tag → 422", lambda c: c.get(f"/api/apps/{PREFIX}pinned/channel-preview"))
    both("N-prev-05", "channel-preview of beta app stable channel",
         lambda c: c.get(f"/api/apps/{PREFIX}beta/channel-preview", params={"tag": "1.9.9"}))

    # quy tắc / repo riêng
    both("N-pref-01", "prefs: custom repo → re-check with that repo",
         lambda c: c.post(f"/api/apps/{PREFIX}same/prefs", json={"custom_repo": "https://github.com/ampt/files"}))
    both("N-pref-02", "prefs: invalid policy level → 400",
         lambda c: c.post(f"/api/apps/{PREFIX}same/prefs", json={"policy": {"level": "huge"}}))
    both("N-pref-03", "prefs: policy saved", lambda c: c.post(f"/api/apps/{PREFIX}same/prefs",
                                                              json={"policy": {"level": "minor", "min_age_days": 3, "days": [0, 2]}}))
    both("N-pref-04", "prefs: policy must be an object → 422",
         lambda c: c.post(f"/api/apps/{PREFIX}same/prefs", json={"policy": [1]}))
    both("N-pref-05", "prefs: default policy stored as empty", lambda c: c.post(f"/api/apps/{PREFIX}same/prefs", json={"policy": {}}))

    # kiểm tra tất cả
    for s, c in ((py, cp), (go, cg)):
        s.sql("DELETE FROM update_cache")
        c.post("/api/system/api-cache/clear")
    both("N-all-01", "check all apps (parallel; distinct requests compared)", lambda c: c.post("/api/updates/check"), sort=True)

    def apps_view(c):
        js = c.get("/api/apps").json()
        return {a["name"]: {k: a.get(k) for k in ("has_update", "version", "remote_version", "target_tag", "channels",
                                                  "update_error", "source_url")}
                for a in js["apps"] if a["name"].startswith(PREFIX)}
    a, b = apps_view(cp), apps_view(cg)
    check("N-all-02", "after check all: /api/apps update fields identical", a == b,
          "\n".join(f"{n}: py={a.get(n)} go={b.get(n)}" for n in sorted(set(a) | set(b)) if a.get(n) != b.get(n)))
    rows = {}
    for s in (py, go):
        rows[s.impl] = {r[0]: r[1:] for r in s.sql("SELECT container_name, image, local_digest, remote_digest, current_version, "
                                                   "remote_version, target_tag, has_update, source_url, changelog, release_tag, "
                                                   "release_url, published_at, error, channels, first_seen_key FROM update_cache")}
    check("N-all-03", "update_cache rows identical (all columns but times)", rows["python"] == rows["go"],
          "\n".join(f"{n}: py={rows['python'].get(n)}\n   go={rows['go'].get(n)}" for n in sorted(set(rows["python"]) | set(rows["go"]))
                    if rows["python"].get(n) != rows["go"].get(n)))
    both("N-all-04", "token: read scope cannot start a check (403)",
         lambda c: c.post("/api/updates/check", headers={"Authorization": "Bearer amp_bad"}))
finally:
    for s in (py, go):
        if s:
            s.destroy()
    teardown()
summary()
