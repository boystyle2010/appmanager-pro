"""Live checks for the compose editor: YAML syntax and well-known Compose mistakes, with line numbers.

`lint(text)` never runs Docker (fast enough to call while typing). `locate_compose_error(text, message)`
turns a `docker compose config` error ("services.web.ports.1 additional properties 'pulished' not allowed")
into the same kind of problem so the editor can mark the line.

A problem: {line, col, len (1-based, chars), sev: error|warning, code, params, msg (English), fix?}
`fix` = {line, col, len, text}: replace `len` chars at line:col with `text`.
"""
from __future__ import annotations

import difflib
import re
from typing import Any, Optional

from ruamel.yaml import YAML
from ruamel.yaml.comments import CommentedMap, CommentedSeq

from app.core import yaml_safe

MAX_PROBLEMS = 50

TOP_KEYS = {"version", "name", "services", "networks", "volumes", "configs", "secrets", "include", "models"}
SERVICE_KEYS = {
    "annotations", "attach", "build", "blkio_config", "cap_add", "cap_drop", "cgroup", "cgroup_parent", "command",
    "configs", "container_name", "cpu_count", "cpu_percent", "cpu_shares", "cpu_period", "cpu_quota",
    "cpu_rt_runtime", "cpu_rt_period", "cpus", "cpuset", "credential_spec", "depends_on", "deploy", "develop",
    "device_cgroup_rules", "devices", "dns", "dns_opt", "dns_search", "domainname", "entrypoint", "env_file",
    "environment", "expose", "extends", "external_links", "extra_hosts", "gpus", "group_add", "healthcheck",
    "hostname", "image", "init", "ipc", "isolation", "labels", "label_file", "links", "logging", "mac_address",
    "mem_limit", "mem_reservation", "mem_swappiness", "memswap_limit", "models", "network_mode", "networks",
    "oom_kill_disable", "oom_score_adj", "pid", "pids_limit", "platform", "ports", "post_start", "pre_stop",
    "privileged", "profiles", "provider", "pull_policy", "pull_refresh_after", "read_only", "restart", "runtime",
    "scale", "secrets", "security_opt", "shm_size", "stdin_open", "stop_grace_period", "stop_signal",
    "storage_opt", "sysctls", "tmpfs", "tty", "ulimits", "use_api_socket", "user", "userns_mode", "uts",
    "volumes", "volumes_from", "working_dir",
}
PORT_KEYS = {"target", "published", "host_ip", "protocol", "app_protocol", "mode", "name"}
VOLUME_KEYS = {"type", "source", "target", "read_only", "consistency", "bind", "volume", "tmpfs", "image"}
HEALTH_KEYS = {"test", "interval", "timeout", "retries", "start_period", "start_interval", "disable"}
LOGGING_KEYS = {"driver", "options"}
DEPENDS_KEYS = {"condition", "restart", "required"}
SVC_NET_KEYS = {"aliases", "ipv4_address", "ipv6_address", "link_local_ips", "mac_address", "driver_opts",
                "priority", "gw_priority", "interface_name"}
BUILD_KEYS = {"context", "dockerfile", "dockerfile_inline", "args", "ssh", "cache_from", "cache_to",
              "additional_contexts", "entitlements", "extra_hosts", "isolation", "labels", "network", "no_cache",
              "platforms", "privileged", "pull", "secrets", "shm_size", "tags", "target", "ulimits"}
DEPLOY_KEYS = {"endpoint_mode", "labels", "mode", "placement", "replicas", "resources", "restart_policy",
               "rollback_config", "update_config"}
NETWORK_KEYS = {"driver", "driver_opts", "attachable", "enable_ipv4", "enable_ipv6", "external", "internal",
                "ipam", "labels", "name"}
VOLUME_TOP_KEYS = {"driver", "driver_opts", "external", "labels", "name"}
RESTART_VALUES = ["no", "always", "on-failure", "unless-stopped"]
PROTOCOLS = ["tcp", "udp", "sctp"]
PULL_POLICIES = ["always", "never", "missing", "build", "if_not_present", "daily", "weekly"]
CONDITIONS = ["service_started", "service_healthy", "service_completed_successfully"]

_SHORT_PORT = re.compile(
    r"^(?:(?:\[[0-9a-fA-F:.]+\]|\d{1,3}(?:\.\d{1,3}){3}):)?"     # host ip
    r"(?:(\d+)(?:-(\d+))?:)?"                                  # published (range)
    r"(\d+)(?:-(\d+))?(?:/(\w+))?$"                            # target (range) / protocol
)

_YAML_HINTS = (
    ("found character '\\t'", "tab"),
    ("found duplicate key", "dup_key"),
    ("mapping values are not allowed", "yaml_mapping"),
    ("could not find expected ':'", "yaml_colon"),
    ("expected <block end>", "yaml_indent"),
    ("did not find expected key", "yaml_indent"),
    ("did not find expected '-' indicator", "yaml_indent"),
    ("while scanning a quoted scalar", "yaml_quote"),
    ("found unexpected end of stream", "yaml_quote"),
    ("found undefined alias", "yaml_alias"),
)


class _Linter:
    def __init__(self, lines: list[str]):
        self.lines = lines
        self.problems: list[dict[str, Any]] = []

    def add(self, line: int, col: int, length: int, code: str, msg: str, sev: str = "error",
            params: Optional[dict] = None, fix: Optional[dict] = None) -> None:
        if len(self.problems) >= MAX_PROBLEMS:
            return
        if any(p["line"] == line and p["col"] == col and p["code"] == code for p in self.problems):
            return
        p = {"line": line, "col": col, "len": max(1, length), "sev": sev, "code": code,
             "params": params or {}, "msg": msg}
        if fix:
            p["fix"] = fix
        self.problems.append(p)

    # ---- positions (ruamel is 0-based) ----
    def key_pos(self, node: Any, key: Any) -> tuple[int, int]:
        try:
            ln, col = node.lc.key(key)
            return ln + 1, col + 1
        except Exception:
            return self.node_pos(node)

    def value_pos(self, node: Any, key: Any) -> tuple[int, int]:
        try:
            ln, col = node.lc.value(key) if isinstance(node, CommentedMap) else node.lc.item(key)
            return ln + 1, col + 1
        except Exception:
            return self.key_pos(node, key) if isinstance(node, CommentedMap) else self.node_pos(node)

    @staticmethod
    def node_pos(node: Any) -> tuple[int, int]:
        try:
            return node.lc.line + 1, node.lc.col + 1
        except Exception:
            return 1, 1

    def value_len(self, line: int, col: int, value: Any) -> int:
        text = self.lines[line - 1] if 0 < line <= len(self.lines) else ""
        rest = text[col - 1:]
        if rest[:1] in ("'", '"'):
            end = rest.find(rest[0], 1)
            return end + 1 if end > 0 else len(rest)
        m = re.match(r"[^#]*?(?=\s+#|\s*$)", rest)
        return len(m.group(0)) if m and m.group(0) else len(str(value))

    # ---- checks ----
    def keys(self, node: Any, allowed: set[str], where: str) -> None:
        if not isinstance(node, CommentedMap):
            return
        for k in node:
            key = str(k)
            if key in allowed or key.startswith("x-"):
                continue
            line, col = self.key_pos(node, k)
            near = difflib.get_close_matches(key, sorted(allowed), n=1, cutoff=0.75)
            if near:
                self.add(line, col, len(key), "unknown_key_fix",
                         f"Unknown key '{key}' in {where}. Did you mean '{near[0]}'?",
                         params={"key": key, "where": where, "fix": near[0]},
                         fix={"line": line, "col": col, "len": len(key), "text": near[0]})
            else:
                self.add(line, col, len(key), "unknown_key",
                         f"'{key}' is not a known key in {where}; docker compose may refuse it.",
                         sev="warning", params={"key": key, "where": where})

    def choice(self, node: CommentedMap, key: str, options: list[str], code: str = "bad_value") -> None:
        val = node.get(key)
        if val is None or isinstance(val, bool):
            return
        sval = str(val)
        if sval in options or "$" in sval:  # ${VAR} is filled in by compose
            return
        line, col = self.value_pos(node, key)
        length = self.value_len(line, col, sval)
        near = difflib.get_close_matches(sval, options, n=1, cutoff=0.6)
        params = {"key": key, "value": sval, "options": ", ".join(options)}
        if near:
            params["fix"] = near[0]
            text = self.lines[line - 1][col - 1:col - 1 + length] if 0 < line <= len(self.lines) else ""
            quote = text[:1] if text[:1] in ("'", '"') else ""
            self.add(line, col, length, "bad_value_fix",
                     f"'{sval}' is not a valid value for {key}. Did you mean '{near[0]}'?", params=params,
                     fix={"line": line, "col": col, "len": length, "text": f"{quote}{near[0]}{quote}"})
        else:
            self.add(line, col, length, code, f"'{sval}' is not a valid value for {key} ({params['options']}).",
                     params=params)

    def port_number(self, node: CommentedMap, key: str) -> None:
        val = node.get(key)
        if val is None:
            return
        sval = str(val).strip()
        if "$" in sval:
            return
        m = re.match(r"^(\d+)(?:-(\d+))?$", sval)
        ok = bool(m) and all(1 <= int(x) <= 65535 for x in m.groups() if x)
        if key == "published" and sval == "":
            ok = True
        if not ok:
            line, col = self.value_pos(node, key)
            self.add(line, col, self.value_len(line, col, sval), "bad_port",
                     f"'{sval}' is not a valid port number (1-65535).", params={"value": sval})

    def service(self, name: str, svc: Any, svcs: CommentedMap) -> None:
        where = f"service '{name}'"
        if svc is None:
            line, col = self.key_pos(svcs, name)
            self.add(line, col, len(name), "empty_service", f"Service '{name}' is empty.", params={"name": name})
            return
        if not isinstance(svc, CommentedMap):
            line, col = self.key_pos(svcs, name)
            self.add(line, col, len(name), "not_map", f"Service '{name}' must be a mapping (key: value lines).",
                     params={"name": name})
            return
        self.keys(svc, SERVICE_KEYS, where)
        typo = any(difflib.get_close_matches(str(k), ["image", "build"], n=1, cutoff=0.75) for k in svc)
        if "image" not in svc and "build" not in svc and "extends" not in svc and not typo:
            line, col = self.key_pos(svcs, name)
            self.add(line, col, len(name), "no_image", f"Service '{name}' needs an 'image' (or 'build').",
                     params={"name": name})
        if "restart" in svc:
            val = str(svc.get("restart"))
            if not re.match(r"^on-failure:\d+$", val):
                self.choice(svc, "restart", RESTART_VALUES)
        if "pull_policy" in svc and not str(svc.get("pull_policy")).startswith("every_"):
            self.choice(svc, "pull_policy", PULL_POLICIES)
        ports = svc.get("ports")
        if isinstance(ports, CommentedSeq):
            for i, p in enumerate(ports):
                if isinstance(p, CommentedMap):
                    self.keys(p, PORT_KEYS, f"ports of '{name}'")
                    if "target" not in p:
                        line, col = self.node_pos(p)
                        self.add(line, col, 1, "port_target", "A port needs 'target' (the port inside the container).")
                    self.port_number(p, "target")
                    self.port_number(p, "published")
                    if "protocol" in p:
                        self.choice(p, "protocol", PROTOCOLS)
                elif p is not None and not isinstance(p, (CommentedSeq, bool)):
                    sval = str(p)
                    if "$" in sval:
                        continue
                    m = _SHORT_PORT.match(sval.strip())
                    bad = not m or any(x and not 1 <= int(x) <= 65535 for x in m.groups()[:4]) or \
                        (m.group(5) and m.group(5) not in PROTOCOLS)
                    if bad:
                        line, col = self.value_pos(ports, i)
                        self.add(line, col, self.value_len(line, col, sval), "bad_port_short",
                                 f"'{sval}' is not a valid port mapping (e.g. \"8080:80\" or \"8080:80/udp\").",
                                 params={"value": sval})
        vols = svc.get("volumes")
        if isinstance(vols, CommentedSeq):
            for v in vols:
                if isinstance(v, CommentedMap):
                    self.keys(v, VOLUME_KEYS, f"volumes of '{name}'")
        env = svc.get("environment")
        if isinstance(env, CommentedMap):
            for k, v in env.items():
                if isinstance(v, (CommentedMap, CommentedSeq)):
                    line, col = self.key_pos(env, k)
                    self.add(line, col, len(str(k)), "env_nested",
                             f"Environment variable '{k}' must have a single value.", params={"key": str(k)})
        elif isinstance(env, CommentedSeq):
            for i, item in enumerate(env):
                if isinstance(item, (CommentedMap, CommentedSeq)):
                    line, col = self.value_pos(env, i)
                    text = self.lines[line - 1].strip() if 0 < line <= len(self.lines) else ""
                    self.add(line, col, len(text), "env_item", "In a list, write variables as KEY=value.")
        hc = svc.get("healthcheck")
        self.keys(hc, HEALTH_KEYS, f"healthcheck of '{name}'")
        self.keys(svc.get("logging"), LOGGING_KEYS, f"logging of '{name}'")
        b = svc.get("build")
        self.keys(b, BUILD_KEYS, f"build of '{name}'")
        self.keys(svc.get("deploy"), DEPLOY_KEYS, f"deploy of '{name}'")
        deps = svc.get("depends_on")
        if isinstance(deps, CommentedMap):
            for dname, d in deps.items():
                self.keys(d, DEPENDS_KEYS, f"depends_on of '{name}'")
                if isinstance(d, CommentedMap) and "condition" in d:
                    self.choice(d, "condition", CONDITIONS)
            others = [str(k) for k in deps]
        elif isinstance(deps, CommentedSeq):
            others = [str(x) for x in deps]
        else:
            others = []
        for other in others:
            if other not in svcs:
                line, col = self.node_pos(deps)
                for i, k in enumerate(deps):
                    if str(k) == other:
                        line, col = self.key_pos(deps, k) if isinstance(deps, CommentedMap) else self.value_pos(deps, i)
                self.add(line, col, len(other), "unknown_service",
                         f"depends_on: there is no service '{other}' in this file.", sev="warning",
                         params={"name": other})
        nets = svc.get("networks")
        if isinstance(nets, CommentedMap):
            for n in nets.values():
                self.keys(n, SVC_NET_KEYS, f"networks of '{name}'")

    def run(self, data: Any) -> None:
        if data is None:
            self.add(1, 1, 1, "empty", "The file is empty.")
            return
        if not isinstance(data, CommentedMap):
            self.add(1, 1, len(self.lines[0]) if self.lines else 1, "not_map",
                     "A compose file must be a mapping (key: value lines).", params={"name": ""})
            return
        self.keys(data, TOP_KEYS, "the top level")
        svcs = data.get("services")
        if "services" not in data:
            self.add(1, 1, 1, "no_services", "The file needs a 'services:' section.")
        elif not isinstance(svcs, CommentedMap) or not svcs:
            line, col = self.key_pos(data, "services")
            self.add(line, col, 8, "no_services", "The file needs a 'services:' section.")
        else:
            for name, svc in svcs.items():
                self.service(str(name), svc, svcs)
        for key, allowed in (("networks", NETWORK_KEYS), ("volumes", VOLUME_TOP_KEYS)):
            block = data.get(key)
            if isinstance(block, CommentedMap):
                for v in block.values():
                    self.keys(v, allowed, f"top-level {key}")


def _yaml_error(lint: _Linter, exc: Exception) -> None:
    mark = getattr(exc, "problem_mark", None) or getattr(exc, "context_mark", None)
    line = (mark.line + 1) if mark else 1
    col = (mark.column + 1) if mark else 1
    problem = str(getattr(exc, "problem", "") or exc).strip()
    context = str(getattr(exc, "context", "") or "")
    full = f"{context} {problem}"
    code = next((c for needle, c in _YAML_HINTS if needle in full), "yaml")
    text = lint.lines[line - 1] if 0 < line <= len(lint.lines) else ""
    length = max(1, len(text) - col + 1) if text else 1
    if code == "dup_key":
        m = re.search(r'found duplicate key "([^"]+)"', full)
        if m:
            length = len(m.group(1))
    lint.add(line, col, length, code, f"YAML: {problem}", params={"detail": problem})


def _tabs(lint: _Linter) -> None:
    for i, text in enumerate(lint.lines, 1):
        m = re.match(r"^[ \t]*", text)
        lead = m.group(0) if m else ""
        if "\t" in lead:
            lint.add(i, 1, len(lead), "tab", "Use spaces, not tabs, to indent YAML.",
                     fix={"line": i, "col": 1, "len": len(lead), "text": lead.replace("\t", "  ")})


def lint(text: str) -> list[dict[str, Any]]:
    """Problems found in a compose file, sorted by line."""
    text = text or ""
    lines = text.split("\n")
    lnt = _Linter(lines)
    _tabs(lnt)
    yaml = YAML()  # round-trip: keeps line numbers
    yaml.allow_duplicate_keys = False
    try:
        data = yaml_safe.load(yaml, text)
    except Exception as exc:
        if not (lnt.problems and "\t" in str(exc)):
            _yaml_error(lnt, exc)
    else:
        lnt.run(data)
    return sorted(lnt.problems, key=lambda p: (p["line"], p["col"]))


def locate_compose_error(text: str, message: str) -> list[dict[str, Any]]:
    """Line(s) for a `docker compose config` error that names a path like services.web.ports.1."""
    try:
        data = yaml_safe.load(YAML(), text or "")
    except Exception:
        return []
    if not isinstance(data, CommentedMap):
        return []
    lines = (text or "").split("\n")
    lnt = _Linter(lines)
    m = re.search(r"((?:services|networks|volumes|configs|secrets)\.[^\s:]+)", message or "")
    if not m:
        return []
    node: Any = data
    parent: Any = None
    last: Any = None
    for part in m.group(1).split("."):
        if isinstance(node, CommentedMap):
            key = next((k for k in node if str(k) == part), None)
            if key is None:
                break
            parent, last, node = node, key, node[key]
        elif isinstance(node, CommentedSeq) and part.isdigit() and int(part) < len(node):
            parent, last, node = node, int(part), node[int(part)]
        else:
            break
    detail = (message or "").strip().splitlines()[-1]
    detail = re.sub(r"^validating [^:]+:\s*", "", detail)[:300]  # drop the temporary file name
    names = re.findall(r"propert(?:y|ies) ('[^']+'(?:,\s*'[^']+')*)", message or "")
    keys = re.findall(r"'([^']+)'", names[0]) if names else []
    for key in keys:
        if isinstance(node, CommentedMap) and key in node:
            line, col = lnt.key_pos(node, key)
            lnt.add(line, col, len(key), "compose", detail, params={"detail": detail})
    if not lnt.problems:
        if parent is None:
            return []
        if isinstance(parent, CommentedMap):
            line, col = lnt.key_pos(parent, last)
        else:
            line, col = lnt.value_pos(parent, last)
        text_line = lines[line - 1] if 0 < line <= len(lines) else ""
        lnt.add(line, col, max(1, len(text_line) - col + 1), "compose", detail, params={"detail": detail})
    return lnt.problems
