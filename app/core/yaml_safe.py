"""
Đọc YAML an toàn (FIX-47): alias trỏ vào chính khối chứa nó (`&a {x: *a}`) hoặc alias lồng nhau phình ra quá lớn bị từ
chối như lỗi cú pháp. Mọi nơi đi trên dữ liệu đã đọc đều đệ quy qua alias nên file như vậy làm tràn ngăn xếp / RAM.
"""
from __future__ import annotations

import io
import re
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
MAX_DEPTH = 100  # khối lồng nhau; sâu hơn thì trình đọc YAML tràn ngăn xếp và báo lỗi không có số dòng
_DEEP = re.compile(r"^ {%d}|(?:- ){%d}" % (MAX_DEPTH, MAX_DEPTH), re.M)


def check(text: str) -> None:
    """Ném ComposerError (có dòng / cột) khi có alias vòng hoặc bung ra quá MAX_NODES / lồng quá MAX_DEPTH. Lỗi cú pháp: để load() báo."""
    if "*" not in text and text.count("[") + text.count("{") < MAX_DEPTH and not _DEEP.search(text):
        return
    # anchor -> số node, hoặc chính khối đang mở. Tên anchor được đặt lại thì alias theo lần đặt GẦN NHẤT.
    bound: dict[str, Any] = {}
    stack: list[list[Any]] = [["", 0]]  # khối đang mở: [anchor, số node]
    for ev in YAML(typ="safe", pure=True).parse(io.StringIO(text)):
        if isinstance(ev, AliasEvent):
            size = bound.get(ev.anchor, 0)
            if isinstance(size, list):
                raise ComposerError(None, None, "found an alias that contains itself", ev.start_mark)
            stack[-1][1] += 1 + size
        elif isinstance(ev, (MappingStartEvent, SequenceStartEvent)):
            if len(stack) > MAX_DEPTH:
                raise ComposerError(None, None, "too many nested levels", ev.start_mark)
            stack.append([ev.anchor or "", 1])
            if ev.anchor:
                bound[ev.anchor] = stack[-1]
            continue
        elif isinstance(ev, ScalarEvent):
            stack[-1][1] += 1
            if ev.anchor:
                bound[ev.anchor] = 1
        elif isinstance(ev, (MappingEndEvent, SequenceEndEvent)):
            done = stack.pop()
            size = done[1]
            if done[0] and bound.get(done[0]) is done:
                bound[done[0]] = size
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
