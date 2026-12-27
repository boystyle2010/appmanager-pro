"""
Đọc YAML an toàn (FIX-47): alias trỏ vào chính khối chứa nó (`&a {x: *a}`) hoặc alias lồng nhau phình ra quá lớn bị từ
chối như lỗi cú pháp. Mọi nơi đi trên dữ liệu đã đọc đều đệ quy qua alias nên file như vậy làm tràn ngăn xếp / RAM.
"""
from __future__ import annotations

import io
from typing import Any

from ruamel.yaml import YAML
from ruamel.yaml.composer import ComposerError
from ruamel.yaml.events import (
    AliasEvent,
    MappingEndEvent,
    MappingStartEvent,
    ScalarEvent,
    SequenceEndEvent,
    SequenceStartEvent,
)

MAX_NODES = 200_000  # số node sau khi bung hết alias; file compose thật chỉ vài nghìn


def check(text: str) -> None:
    """Ném ComposerError (có dòng / cột) khi có alias vòng hoặc bung ra quá MAX_NODES. Lỗi cú pháp: để load() báo."""
    if "*" not in text:
        return
    sizes: dict[str, int] = {}
    stack: list[list[Any]] = [["", 0]]  # khối đang mở: [anchor, số node]
    for ev in YAML(typ="safe", pure=True).parse(io.StringIO(text)):
        if isinstance(ev, AliasEvent):
            if any(s[0] == ev.anchor for s in stack[1:]):
                raise ComposerError(None, None, "found an alias that contains itself", ev.start_mark)
            stack[-1][1] += 1 + sizes.get(ev.anchor, 0)
        elif isinstance(ev, (MappingStartEvent, SequenceStartEvent)):
            stack.append([ev.anchor or "", 1])
            sizes.pop(ev.anchor or "", None)
            continue
        elif isinstance(ev, ScalarEvent):
            stack[-1][1] += 1
            if ev.anchor:
                sizes[ev.anchor] = 1
        elif isinstance(ev, (MappingEndEvent, SequenceEndEvent)):
            anchor, size = stack.pop()
            if anchor:
                sizes[anchor] = size
            stack[-1][1] += size
        if stack[-1][1] > MAX_NODES:
            raise ComposerError(None, None, "too many nested aliases", ev.start_mark)


def load(y: YAML, text: str) -> Any:
    try:
        check(text)
    except ComposerError:
        raise
    except Exception:
        pass  # lỗi cú pháp: load() bên dưới báo đúng câu như trước
    return y.load(text)
