"""
Đối chiếu container với file compose (FIX-42).

Nhãn com.docker.compose.* không chứng minh được container thuộc file compose đó: nhãn cũng có thể nằm sẵn trong image, nên
một image lạ chạy bằng docker run chỉ được sang file của app khác. File chỉ được nhận khi nó thật sự khai báo service này
VÀ (image khớp, hoặc chính Docker Compose đã gắn nhãn cho container).
"""
from __future__ import annotations

import os
from dataclasses import dataclass, field
from typing import Any

from ruamel.yaml import YAML

from app.core import yaml_safe

LBL_HASH = "com.docker.compose.config-hash"


@dataclass
class _Info:
    readable: bool = False
    include: bool = False  # có include: -> service có thể nằm ở file khác
    images: dict[str, str] = field(default_factory=dict)  # service -> image ("" = không ghi, vd build)


_cache: dict[str, tuple[tuple[int, int], _Info]] = {}


def _info(path: str) -> _Info:
    try:
        st = os.stat(path)
    except OSError:
        return _Info()
    stamp = (st.st_mtime_ns, st.st_size)
    hit = _cache.get(path)
    if hit and hit[0] == stamp:
        return hit[1]
    info = _read(path)
    if len(_cache) > 500:
        _cache.clear()
    _cache[path] = (stamp, info)
    return info


def _read(path: str) -> _Info:
    y = YAML(typ="safe", pure=True)
    y.allow_duplicate_keys = True
    try:
        with open(path, encoding="utf-8") as f:
            data = yaml_safe.load(y, f.read())
    except Exception:
        return _Info()
    if not isinstance(data, dict):
        return _Info()
    out = _Info(readable=True, include=data.get("include") is not None)
    services = data.get("services")
    if isinstance(services, dict):
        for name, svc in services.items():
            img = svc.get("image") if isinstance(svc, dict) else None
            out.images[str(name)] = "" if img is None or isinstance(img, (dict, list)) else str(img).strip()
    return out


def image_repo(ref: str) -> str:
    """Tên image không có tag / digest, dạng đầy đủ ("nginx" = "docker.io/library/nginx")."""
    ref = (ref or "").strip().split("@", 1)[0]
    if ref.rfind(":") > ref.rfind("/"):
        ref = ref[: ref.rfind(":")]
    ref = ref.lower()
    first, slash, rest = ref.partition("/")
    if not slash:
        return "docker.io/library/" + ref
    if first in ("index.docker.io", "registry-1.docker.io"):
        first = "docker.io"
    if first == "docker.io" and "/" not in rest:
        return "docker.io/library/" + rest
    if "." not in first and ":" not in first and first != "localhost":
        return "docker.io/" + ref
    return first + "/" + rest


@dataclass
class Provenance:
    """Những gì biết về container để đối chiếu với một file compose."""
    labels: dict[str, str]
    image_labels: dict[str, str]
    image_known: bool  # đọc được image (không thì không biết nhãn nào có sẵn trong image)
    refs: list[str]  # image của container: Config.Image + các tag / digest của image đó

    @property
    def by_compose(self) -> bool:
        """Do chính Docker Compose tạo: Compose luôn ghi đè nhãn của image, và mã băm cấu hình không thể trùng với
        giá trị có sẵn trong image."""
        value = self.labels.get(LBL_HASH) or ""
        return bool(self.image_known and value and value != (self.image_labels.get(LBL_HASH) or ""))

    def owns(self, service: str, path: str) -> bool:
        """File `path` có đúng là file compose của container không."""
        if not service:
            return False
        info = _info(path)
        if not info.readable:  # file đang hỏng cú pháp: vẫn cho mở để sửa khi nhãn đáng tin
            return self.by_compose
        if service not in info.images:
            return info.include and self.by_compose
        if self.by_compose:  # image ghi bằng biến, build tại chỗ, hoặc vừa đổi trong file mà chưa áp dụng
            return True
        img = info.images[service]
        return bool(img and "$" not in img and any(image_repo(r) == image_repo(img) for r in self.refs if r))

    def pick(self, service: str, files: list[str]) -> str:
        """
        App chạy từ nhiều file (`docker compose -f a.yml -f b.yml`): file để xem / sửa / nâng tag = file SAU CÙNG ghi image
        của service (file đó có hiệu lực). "" = không file nào khai báo service này.
        Chỉ nhận khi chính Compose tạo container: các file này sẽ được chạy cùng nhau, nhãn giả có thể kèm một file lạ.
        """
        if not service or not self.by_compose:
            return ""
        if not _info(files[0]).readable:  # đang hỏng cú pháp: vẫn cho mở để sửa
            return files[0]
        found = image = ""
        include = False
        for f in files:
            info = _info(f)
            include = include or info.include
            if service in info.images:
                found = f
                image = f if info.images[service] else image
        return image or found or (files[0] if include else "")


def of(labels: dict[str, str], image_labels: dict[str, str], image: Any, image_ref: str) -> Provenance:
    refs = [image_ref]
    if image:
        refs += list(image.tags or []) + list((image.attrs or {}).get("RepoDigests") or [])
    return Provenance(labels, image_labels, bool(image), [r for r in refs if r])
