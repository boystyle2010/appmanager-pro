"""Thông tin trang Giới thiệu: phần mềm đang chạy và máy chủ (cùng các trường với bản Go)."""
import os
import platform
import socket
import time
from pathlib import Path

_STARTED = time.monotonic()
_ARCH = {"x86_64": "amd64", "aarch64": "arm64", "armv7l": "arm", "armv6l": "arm"}


def _read(path: str) -> str:
    try:
        return Path(path).read_text(encoding="utf-8").strip()
    except OSError:
        return ""


def _lan_ip() -> str:
    forced = os.environ.get("AMP_LAN_IP", "").strip()
    if forced:
        return forced
    try:
        for info in socket.getaddrinfo(socket.gethostname(), None, socket.AF_INET, socket.SOCK_STREAM):
            ip = info[4][0]
            if ip and not ip.startswith("127."):
                return ip
    except OSError:
        pass
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("10.255.255.255", 1))
        return s.getsockname()[0]
    except OSError:
        return ""
    finally:
        s.close()


def _self_image(docker_ok: list[bool]) -> str:
    try:
        from docker.errors import DockerException, NotFound

        from app.core.docker_client import get_docker_client

        client = get_docker_client()
        client.ping()
        docker_ok.append(True)
    except Exception:
        return ""
    host = socket.gethostname()
    for name in (host, "appmanager-pro"):
        if not name:
            continue
        try:
            return str(client.containers.get(name).attrs.get("Config", {}).get("Image") or "")
        except NotFound:
            continue
        except DockerException:
            return ""
    return ""


def collect(build: str) -> dict:
    """Các khoá và thứ tự cố định — bản Go trả cùng các khoá này.
    `build` = mã build của các file đang chạy; bản Python không biết giờ dựng nên `built` để trống.
    Không lấy hai giá trị này từ biến môi trường: người chỉ xem cũng đọc được trang này."""
    up = _read("/proc/uptime").split()
    host_seconds = int(float(up[0])) if up else 0
    docker_ok: list[bool] = []
    image = _self_image(docker_ok)
    machine = platform.machine()
    from app.core.docker_client import APP_VERSION

    return {
        "version": APP_VERSION,
        "build": build,
        "built": "",
        "image": image,
        "runtime": "python",
        "runtime_version": platform.python_version(),
        "hostname": socket.gethostname(),
        "os": platform.system().lower(),
        "arch": _ARCH.get(machine, machine),
        "kernel": _read("/proc/sys/kernel/osrelease"),
        "cpus": os.cpu_count() or 0,
        "docker": bool(docker_ok),
        "lan_ip": _lan_ip(),
        "host_seconds": host_seconds,
        "app_seconds": int(time.monotonic() - _STARTED),
    }
