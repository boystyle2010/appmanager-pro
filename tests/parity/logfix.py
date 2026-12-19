"""Dữ liệu mẫu cho nhóm L (log / WebSocket, bước 2.4) trên Docker THẬT — dùng chung cho t_l_logs.py và cross/x_logs.py.
Container tên `ampl-…`: log (lỗi / cảnh báo / Traceback / mã màu / Unicode / byte hỏng / \\r / stderr), tty (-t, UTF-8),
short (thoát sau 4 giây)."""
import time

import websockets.sync.client as wsc
from websockets.exceptions import ConnectionClosed

import dockerfix

BUSY = dockerfix.BUSY
P = "ampl-"

# Nội dung log: lỗi / cảnh báo / khối Traceback thụt lề / mã màu / Unicode / byte hỏng / \r / stderr
SCRIPT = r"""
printf 'plain line one\n'
printf '\033[31mERROR\033[0m something broke\n'
printf 'Traceback (most recent call last):\n'
printf '  File "x.py", line 1\n'
printf '    raise Foo\n'
printf 'normal after\n'
printf 'WARNING: disk almost full\n'
printf 'level=warn msg=slow\n'
printf '[E] short error\n'
printf '\303\251error glued to a letter\n'
printf 'app \305\277egfault here\n'
printf 'Name: \316\237\316\224\316\237\316\243 done\n'
printf 'bad bytes \377\376 and \342\202 end\n'
printf 'cr line\rafter cr\n'
printf 'foo bar baz\n'
printf 'foo only\n'
printf 'deprecated: old api\n' >&2
printf '\033]0;title\007osc gone\n'
i=1; while [ $i -le 120 ]; do echo "filler $i"; i=$((i+1)); done
trap 'exit 0' TERM; while true; do sleep 1; done
"""
TTY_SCRIPT = r"""printf 'tty \303\251\303\250 \342\234\223 done\n'; trap 'exit 0' TERM; while true; do sleep 1; done"""


def setup_containers():
    for n in ("log", "tty", "short"):
        dockerfix.sh("docker", "rm", "-f", P + n, check=False)
    dockerfix.sh("docker", "run", "-d", "--name", P + "log", BUSY, "sh", "-c", SCRIPT)
    dockerfix.sh("docker", "run", "-d", "-t", "--name", P + "tty", BUSY, "sh", "-c", TTY_SCRIPT)
    dockerfix.sh("docker", "run", "-d", "--name", P + "short", BUSY, "sh", "-c", "echo short-lived; sleep 4")
    time.sleep(2)


def teardown_containers():
    for n in ("log", "tty", "short"):
        dockerfix.sh("docker", "rm", "-f", P + n, check=False)


def ws_url(srv, path):
    return srv.url.replace("http://", "ws://") + path


def ws_collect(srv, path, cookie="", origin=None, seconds=3.0, max_msgs=1000):
    """(tin nhắn, mã đóng hoặc None nếu vẫn mở khi hết giờ)."""
    h = {}
    if origin is not False:
        h["Origin"] = origin or srv.url
    if cookie:
        h["Cookie"] = f"amp_session={cookie}"
    msgs, code = [], None
    try:
        with wsc.connect(ws_url(srv, path), additional_headers=h, open_timeout=10, max_size=None) as ws:
            end = time.time() + seconds
            while time.time() < end and len(msgs) < max_msgs:
                try:
                    msgs.append(ws.recv(timeout=max(0.05, end - time.time())))
                except TimeoutError:
                    break
    except ConnectionClosed as e:
        code = e.rcvd.code if e.rcvd else 1006
    return msgs, code
