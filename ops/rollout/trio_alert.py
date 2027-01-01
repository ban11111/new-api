"""Monitor the local rollout and its private heartbeat feed. No release writes."""

import datetime
import fcntl
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import sys
import tempfile
import time


HOSTS = ("vps-contabo", "vps", "vps-1")
LOCKS = {41: "vps-1", 42: "vps", 51: "vps-contabo"}
BUSY = {46: "vps-1", 47: "vps", 52: "vps-contabo"}
TEST = "星织发布告警演练\n本次仅检查系统告警话题是否可达，无需处理。"
ZONE = datetime.timezone(datetime.timedelta(hours=8))


class DeliveryError(Exception):
    def __init__(self, delay=0, *, rejected=False):
        super().__init__("delivery not confirmed")
        self.delay = delay
        self.rejected = rejected


def require(ok):
    if not ok:
        raise ValueError("invalid monitoring input")


def digest(data):
    return hashlib.sha256(json.dumps(data, sort_keys=True, separators=(",", ":")).encode()).hexdigest()


def read_json(path):
    return json.loads(path.read_bytes())


def destination(credentials):
    token, _ = read_json(credentials / "telegram")
    topic = read_json(credentials / "telegram.topic")
    group, thread = topic["chat_id"], topic["message_thread_id"]
    require(isinstance(token, str) and re.fullmatch(r"[1-9][0-9]{4,15}:[A-Za-z0-9_-]{20,128}", token))
    require(type(group) is int and group < 0 and type(thread) is int and thread > 0)
    return token, group, thread


def api(token, method, **form):
    require(method in ("getMe", "getChat", "getChatMember", "sendMessage"))
    conn = http.client.HTTPSConnection("api.telegram.org", timeout=10)
    try:
        try:
            conn.connect()
        except OSError:
            # DNS/TCP/TLS failed before any HTTP request bytes were sent.
            raise DeliveryError(rejected=True) from None
        conn.request("POST", "/bot" + token + "/" + method, json.dumps(form).encode(),
                     {"Content-Type": "application/json"})
        reply = conn.getresponse()
        if reply.status == 429:
            try:
                raw = reply.read(65537)
                require(len(raw) <= 65536)
                seconds = json.loads(raw).get("parameters", {}).get("retry_after")
            except Exception:
                seconds = None
            delay = seconds if type(seconds) is int and seconds > 0 else 60
            raise DeliveryError(delay, rejected=True)
        raw = reply.read(65537)
        require(len(raw) <= 65536)
        data = json.loads(raw)
        if data.get("ok") is False and (reply.status == 200 or 400 <= reply.status < 500) and reply.status != 408:
            raise DeliveryError(rejected=True)
        require(reply.status == 200 and data.get("ok") is True)
        return data["result"]
    finally:
        conn.close()


def probe(credentials):
    """Only group permissions can be verified without a delivery receipt."""
    token, group, _ = destination(credentials)
    bot = api(token, "getMe")
    uid = bot["id"]
    require(bot["is_bot"] is True and type(uid) is int and uid > 0)
    chat = api(token, "getChat", chat_id=group)
    require(type(chat["id"]) is int and chat["id"] == group
            and chat["type"] == "supergroup" and chat["is_forum"] is True)
    user = api(token, "getChatMember", chat_id=group, user_id=uid)
    require(type(user["user"]["id"]) is int and user["user"]["id"] == uid
            and user["user"]["is_bot"] is True)
    role = user["status"]
    require(role in ("administrator", "creator")
            or (role == "member" and chat.get("permissions", {}).get("can_send_messages") is True)
            or (role == "restricted" and user["is_member"] is True
                and user["can_send_messages"] is True))


def notify(credentials, message):
    """The dedicated topic overrides the legacy recipient, without a fallback."""
    try:
        token, group, thread = destination(credentials)
        result = api(token, "sendMessage", chat_id=group, message_thread_id=thread, text=message)
        require(type(result["message_id"]) is int and result["message_id"] > 0
                and type(result["chat"]["id"]) is int and result["chat"]["id"] == group
                and type(result["message_thread_id"]) is int and result["message_thread_id"] == thread)
    except DeliveryError:
        raise
    except Exception:
        raise DeliveryError() from None


def unit(role, *properties):
    # A DynamicUser reads properties through the system bus, without polkit prompts.
    args = ["systemctl", "--system", "--no-pager", "--no-ask-password",
            "show", "xingzhi-release." + role]
    data = subprocess.check_output(
        [*args, *["-p" + name for name in properties]], timeout=4,
        stderr=subprocess.DEVNULL, text=True,
    )
    result = dict(line.split("=", 1) for line in data.splitlines() if "=" in line)
    require(all(field in result for field in properties))
    return result


def observation():
    timer = unit("timer", "ActiveState", "UnitFileState")
    service = unit("service", "ActiveState", "Result", "ExecMainStatus")
    return (timer["ActiveState"] == "active" and timer["UnitFileState"] == "enabled",
            service["ActiveState"], service["Result"], int(service["ExecMainStatus"]))


def release_version(item):
    sha, version = item["sha"], item["version"]
    require(re.fullmatch("[a-f0-9]{40}", sha)
            and re.fullmatch(r"v[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}-[0-9]{8}-" + sha[:8], version))
    return version


def drain_time(state, identifier):
    for row in reversed(state["history"]):
        if row["source"] != identifier or row["mode"] not in ("forward", "rollback", "trial"):
            continue
        marker = row["mode"] + " complete " + row["dest"]
        for stamp, event in reversed(state["events"]):
            if event == marker:
                return stamp
    raise ValueError("missing drain origin")


def snapshot_status(events, required=None):
    """Replay failures by release. A retry intent alone never opens or clears an incident."""
    pending = dict(required or {})
    verified = 0
    for stamp, event in events:
        match = re.fullmatch(r"mandatory snapshot (failed|verified) ([a-f0-9]{40})", event)
        if not match:
            continue
        sha = match[2]
        if match[1] == "failed":
            pending[sha] = max(stamp, pending.get(sha, 0))
        elif sha in pending and stamp >= pending[sha]:
            del pending[sha]
            verified = max(stamp, verified)
    return pending, verified


def capacity_detail(state):
    history = state.get("capacity_history")
    if not history or history[-1]["event"] != len(state["events"]) - 1:
        return "", None
    sample = history[-1]
    labels = {"cpu_milli": ("CPU 余量", "毫核"), "memory_mb": ("可用内存", "MiB"),
              "disk_mb": ("可用磁盘", "MiB"), "ports": ("可用端口", "个")}
    lines = []
    identity = [sample["event"], sample["sha"]]
    for row in sample["shortages"]:
        host, resource, actual = row["host"], row["resource"], int(row["actual"])
        if host in HOSTS:
            label, unit = labels[resource]
            limit = int(row["minimum"])
            lines.append(f"{host} {label} {actual} {unit}，最低 {limit} {unit}")
        else:
            require(host == "cluster")
            pool = {"sql": "PostgreSQL", "redis": "Redis"}[resource]
            limit = int(row["maximum"])
            parts = []
            for name in HOSTS:
                suffix = " 离线预留" if name == "vps-1" and row["offline_aux"] else ""
                parts.append(f"{name}{suffix} {int(row['nodes'][name])}")
            parts.append(f"公共预留 {int(row['reserve'])}")
            lines.append(f"集群 {pool} 预计连接数 {actual}，上限 {limit}（{'、'.join(parts)}）")
        identity.append([host, resource, limit])
    return "\n" + "\n".join(lines), identity


def evaluate(state, heartbeat, runtime, now, snapshot=None):
    """Return fixed labels only. Event text, remote diagnostics and credential data never leave here."""
    require(state["schema"] == 3 and type(state["frozen"]) is bool)
    version = release_version(state["live"])
    last, commit = heartbeat.split()
    last = int(last)
    require(0 <= last <= now + 5 and re.fullmatch("[a-f0-9]{40}", commit))
    timer, phase, result, code = runtime
    running = phase not in ("inactive", "failed")
    failed = not running and (phase == "failed" or result != "success" or code != 0)
    events = state["events"]
    frozen, transition = state["frozen"], state["running"]
    issues = {}
    if not timer:
        issues["timer"] = "🔴 旧 VPS 的发布巡检定时器未正常启用"
    if not frozen and now - last > 360:
        issues["stale"] = "🔴 超过 6 分钟未完成发布巡检，请检查任务和发布锁"
    if transition and (frozen or failed):
        issues["interrupted"] = "🔴 发布交接尚未完成，请核对各节点实际接流版本"
    if frozen:
        issues["frozen"] = "🔴 发布队列已冻结，请核查三节点状态"
        for _, event in reversed(events):
            if event.startswith(("operator resumed", "forward complete ", "operator freeze")):
                break
            if event.startswith("rollback complete "):
                history = state["history"]
                trial = (state.get("rehearsal") or {}).get("candidate")
                if not history or not trial or history[-1]["source"] != trial:
                    issues["frozen"] = "🟠 回滚已完成，发布队列仍冻结，请核对失败版本"
                break
    if failed:
        if code in LOCKS:
            issues["lock"] = f"🔴 未能确认 {LOCKS[code]} 的发布锁，请检查连接与持锁进程"
        elif code in BUSY:
            issues["busy"] = f"🟡 {BUSY[code]} 的发布锁已连续多轮被占用"
        elif code == 43:
            issues["throttle"] = "🟡 发布探测触发 HTTP 429，请核查探测频率和限流窗口"
        elif code != 50 and not frozen:
            issues["failed"] = "🔴 本轮发布巡检失败，请查看旧 VPS 上的发布服务状态"

    if state["behind"]:
        isolated = False
        for _, event in reversed(events):
            if event == "both ingresses exclude auxiliary":
                isolated = True
                break
            if event in ("isolating auxiliary", "verified auxiliary rejoin"):
                break
        issues["aux"] = ("🟡 vps-1 已隔离，两台主力承担流量，等待补齐版本并重新接入"
                         if isolated else "🔴 vps-1 隔离尚未确认，请核对两个入口")

    if state["pending"] and events[-1][1] == "waiting for capacity":
        issues["capacity"] = "🟡 容量不足，新版本等待发布，当前版本继续服务"
    if state.get("previous") and events[-1][1] == "waiting for rollback capacity":
        issues["standby"] = "🟡 可用容量不足，回滚备用版本尚未核验"

    for category in ("capacity", "standby", "frozen"):
        if category in issues:
            issues[category] += capacity_detail(state)[0]
            break

    pending, verified = snapshot if snapshot is not None else snapshot_status(events)
    if pending:
        issues["snapshot"] = "🔴 迁移前快照尚未验证成功，请检查加密备份和校验回执"

    for retired in state["retired"]:
        identifier = digest(retired)
        started = drain_time(state, identifier)
        done = state["drained"].get(identifier, [])
        remaining = [n for n in HOSTS if n not in done]
        if now - started >= 1800 and remaining:
            old_version = release_version(retired)
            issues["drain-" + identifier] = (
                f"🟡 旧版 {old_version} 排空已超过 30 分钟\n尚未确认的节点为 {'、'.join(remaining)}"
            )

    # An active job, an old heartbeat, or an earlier release is never recovery evidence.
    success = (timer and not running and not failed and not transition and not frozen
               and not pending and last > verified
               and commit == state["live"]["sha"] and now - last <= 360)
    return version, issues, last if success else 0


def save(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as file:
        json.dump(data, file, sort_keys=True)
        file.flush()
        os.fsync(file.fileno())
    os.replace(file.name, path)
    fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def deliver(credentials, record, previous, accepted, message, now):
    """Reserve the event under the caller's lock before any possible delivery."""
    if now < previous.get("retry", 0):
        return
    committed = accepted.copy()
    committed.pop("uncertain", None)
    save(record, dict(committed, uncertain=True))
    try:
        notify(credentials, message)
    except DeliveryError as error:
        # Timeouts, malformed acknowledgements and process death leave the
        # reservation intact. Only an explicit refusal permits a short retry.
        if error.rejected:
            failures = min(previous.get("failures", 0) + 1, 6)
            delay = max(error.delay, min(600, 30 * 2 ** (failures - 1)))
            save(record, dict(previous, retry=now + delay, failures=failures))
        raise
    except Exception:
        raise DeliveryError() from None
    save(record, committed)


# Only the controller observes the mutable release journal. Only the standby
# announces loss/return of its monitoring feed. Neither can replay the other's
# notifications, even when both still have Internet access during a partition.
SOURCE = "10.79.44.1"
LISTENER = ("10.79.44.2", 19438)
SILENCE = 120
MIN_STABLE = 25
MAX_GAP = 70
LABELS = {
    "unknown": "无法核实",
    "frozen": "队列冻结",
    "running": "发布交接中",
    "warning": "有待核查事项",
    "queued": "有版本等待发布",
    "checking": "等待巡检确认",
    "ok": "巡检通过",
}
FRAME = re.compile(
    rb"XZ1 ([0-9]{10}) (-|v[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}-[0-9]{8}-[a-f0-9]{8}) "
    rb"([a-z]{2,8}) (0|[0-9]{10})"
)


def heartbeat(state, version, issues, success, now):
    if not version:
        code = "unknown"
    elif state["frozen"]:
        code = "frozen"
    elif state["running"]:
        code = "running"
    elif issues:
        code = "warning"
    elif state["pending"]:
        code = "queued"
    else:
        code = "ok" if success else "checking"
    proof = success if code in ("ok", "queued") else 0
    return f"XZ1 {now} {version or '-'} {code} {proof}".encode("ascii")


def publish(packet):
    # A failed mesh must not interrupt the primary's independent notifications.
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.settimeout(1)
            sock.bind((SOURCE, 0))
            sock.sendto(packet, LISTENER)
    except OSError:
        print("Release heartbeat unavailable", file=sys.stderr)


def sample(packet, now, previous):
    match = FRAME.fullmatch(packet)
    if not match:
        return
    stamp, version, code, proof = (item.decode("ascii") for item in match.groups())
    stamp, proof = int(stamp), int(proof)
    if (stamp <= previous.get("stamp", 0) or not now - 15 <= stamp <= now + 5
            or code not in LABELS or (code == "unknown") != (version == "-")
            or (proof and (code not in ("ok", "queued") or not stamp - 360 <= proof <= stamp + 5))
            or (code == "ok" and not proof)):
        return
    return dict(seen=now, stamp=stamp, version=version, code=code, proof=proof)


def local_time(stamp):
    return datetime.datetime.fromtimestamp(stamp, ZONE).strftime("%Y-%m-%d %H:%M:%S")


def watch(credentials, record, now, packet=b"", *, bound=True):
    """Persist a single incident across flaps, observer restarts and uncertain replies."""
    if not record.exists():
        save(record, dict(seen=now, code="unknown", version="-", outage=0))
    previous = read_json(record)
    update = sample(packet, now, previous)
    if update:
        # A gap, a version change or a bad observation breaks the recovery streak.
        stable = previous.get("stable", 0)
        if (now - previous["seen"] > MAX_GAP or previous["version"] != update["version"]):
            stable = 0
        if update["code"] not in ("ok", "queued", "checking"):
            stable = 0
        elif previous["outage"] and not stable:
            stable = now
        link = previous.get("link", 0)
        if not 0 <= now - previous["seen"] <= MAX_GAP:
            link = 0
        previous.update(update, stable=stable, link=(link or now) if previous["outage"] else 0)
        save(record, previous)

    if now < previous.get("retry", 0):
        return
    age = now - previous["seen"]
    outage = previous["outage"]
    version = previous["version"]
    if outage and previous.get("uncertain") and age >= SILENCE and now - previous["notice"] >= 1800:
        lines = ["🔴 旧 VPS 的发布告警心跳仍未恢复",
                 "上一次通知没有收到明确回执。Contabo 继续监测，请核查发布控制端。"]
        next_outage = outage
    elif not outage and age >= SILENCE:
        lines = ["🔴 Contabo 已接管发布告警",
                 "至少 2 分钟未收到旧 VPS 的告警心跳。请检查主机、私网和监控服务，暂停发布。"]
        if not bound:
            lines.append("Contabo 暂时无法监听私网心跳地址。")
        if previous.get("stamp"):
            lines.append("最后一次观测于北京时间 " + local_time(previous["stamp"])
                         + "\n当时状态为" + LABELS[previous["code"]]
                         + ("，版本 " + version if version != "-" else ""))
        lines.append("当前发布状态未知。发布控制权仍在旧 VPS。")
        next_outage = now
    elif (outage and 0 <= age <= 15 and previous.get("stable")
          and previous["seen"] - previous["stable"] >= MIN_STABLE
          and previous["proof"] > max(outage, previous["stable"]) + 5):
        lines = ["🟢 旧 VPS 的发布告警心跳已恢复，Contabo 已结束接管",
                 "已收到连续心跳和故障后的成功巡检，版本 " + version]
        next_outage = 0
    elif (outage and 0 <= age <= 15 and previous.get("link")
          and previous["seen"] - previous["link"] >= SILENCE):
        # The primary can be frozen for days. Re-arm loss detection independently
        # without claiming success or re-announcing individual release issues.
        lines = ["🟡 旧 VPS 的告警心跳已持续恢复 2 分钟",
                 "仅确认监控链路恢复，尚未核实发布巡检成功。请查看旧 VPS 的发布状态。"]
        next_outage = 0
    else:
        return

    accepted = {k: v for k, v in previous.items() if k not in ("retry", "failures")}
    accepted.update(outage=next_outage, stable=0, link=0, notice=now)
    lines.append("北京时间 " + local_time(now))
    deliver(credentials, record, previous, accepted, "星织三节点发布\n" + "\n\n".join(lines), now)


def standby(credentials, record):
    destination(credentials)
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
        sock.settimeout(2)
        bound = False
        while True:
            packet = b""
            try:
                if not bound:
                    sock.bind(LISTENER)
                    bound = True
                data, peer = sock.recvfrom(129)
                if peer[0] == SOURCE:
                    packet = data
            except TimeoutError:
                pass
            except OSError:
                # Keep watching the deadline even if the mesh is late at boot.
                time.sleep(2)
            try:
                watch(credentials, record, int(time.time()), packet, bound=bound)
            except DeliveryError:
                print("Standby delivery not confirmed", file=sys.stderr, flush=True)


def network_issues(credentials, state, now):
    issues = {}
    healthy = {}
    samples = read_json(credentials / "peers")
    samples["vps"] = read_json(credentials / "network")
    for name in HOSTS:
        if name == "vps-1" and state["behind"]:
            continue
        row = samples.get(name, {})
        age = now - row.get("at", 0)
        if row.get("host") != name or not -2 <= age <= (45 if name == "vps" else 360):
            issues["network-" + name] = f"🟠 {name} 网络采样已中断，请检查采样任务和节点连通性"
            continue
        labels = []
        recent = {k for k, t in row["recent"].items() if 0 <= now - t < 180}
        for peer in HOSTS:
            if peer == "vps-1" and state["behind"]:
                continue
            for kind, label in (("public", "公网"), ("mesh", "WireGuard")):
                if peer + "/" + kind in recent:
                    labels.append(f"到 {peer} 的{label}探测异常")
        if "rx" in recent:
            labels.append("公网网卡持续高收包")
        if "retrans" in recent:
            labels.append("TCP 重传升高")
        if labels:
            issues["network-" + name] = f"🟠 {name} 近 3 分钟" + "、".join(labels) + "，请查看该机网络采样记录"
        else:
            healthy["network-" + name] = row["at"]
    return issues, healthy


def check(credentials, record, now, *, dry=False, broadcast=False):
    previous = read_json(record) if not dry and record.exists() else {"sent": {}}
    sent = previous.get("sent", {})
    try:
        state = read_json(credentials / "journal")
        snapshot = snapshot_status(state["events"], sent.get("snapshot", {}).get("required"))
        version, issues, success = evaluate(
            state, (credentials / "last-ok").read_text(), observation(), now, snapshot
        )
    except Exception:
        state = {}
        version, issues, success = "", {"input": "🔴 无法核实三节点发布状态，请检查本机监控数据"}, 0
    healthy = {}
    if state and (credentials / "network").exists():
        try:
            network, healthy = network_issues(credentials, state, now)
            issues.update(network)
        except Exception:
            issues["network"] = "🟠 无法核实网络采样记录"
    if dry:
        require("input" not in issues)
        print("incidents", ",".join(sorted({k.split("-")[0] for k in issues})) or "none")
        return
    if broadcast:
        publish(heartbeat(state, version, issues, success, now))
    if now < previous.get("retry", 0):
        return
    pending = sent.copy()
    lines = []
    for category, text in issues.items():
        prior = sent.get(category)
        interval = 3600 if category.startswith("drain-") else 1800
        required = snapshot[0] if category == "snapshot" else {}
        # Report changed blockers immediately, without paging on every load fluctuation.
        identity = capacity_detail(state)[1] if category in ("capacity", "standby", "frozen") else None
        signature = digest([version, identity or text, sorted(required)])
        if prior and prior["signature"] == signature and now - prior["at"] < interval:
            continue
        lines.append(text)
        pending[category] = {"signature": signature, "at": now}
        if required:
            pending[category]["required"] = required
    recovered = False
    for category, entry in sent.items():
        if category in issues:
            continue
        if category.startswith("network-"):
            # Only a newer sample from that host proves recovery, even during a freeze.
            if healthy.get(category, 0) <= entry["at"]:
                continue
            lines.append("🟢 " + category[8:] + " 网络采样恢复正常")
        elif success <= entry["at"]:
            continue
        elif category.startswith("drain-"):
            old_id = category[6:]
            if old_id == digest(state["live"]):
                # A previously draining generation may have been restored.
                del pending[category]
                continue
            if set(state["drained"].get(old_id, [])) != set(HOSTS):
                continue
            lines.append("🟢 旧版本已在三节点排空")
        else:
            recovered = True
        del pending[category]
    if recovered:
        lines.append("🟢 发布巡检已恢复，双入口和三台网关均已核验" if not issues
                     else "🟢 部分发布异常已解除，仍有事项待处理")
    if lines:
        if version:
            lines.append("当前发布记录为 " + version)
        lines.append("北京时间 " + local_time(now))
        return deliver(credentials, record, previous, {"sent": pending},
                       "星织三节点发布\n" + "\n\n".join(lines), now)
    if pending != sent or previous.get("failures"):
        save(record, {"sent": pending})


def main(args):
    require(args in ([], ["--check"], ["--probe"], ["--test"], ["--publish"], ["--standby"]))
    credentials = Path(os.environ["CREDENTIALS_DIRECTORY"])
    if args == ["--probe"]:
        probe(credentials)
        print("Bot group permission confirmed")
        return
    if args == ["--test"]:
        notify(credentials, TEST)
        print("Test receipt confirmed")
        return
    if args == ["--check"]:
        check(credentials, None, int(time.time()), dry=True)
        return
    root = Path(os.environ["STATE_DIRECTORY"])
    with (root / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args == ["--standby"]:
            return standby(credentials, root / "watch.json")
        check(credentials, root / "notice.json", int(time.time()), broadcast=args == ["--publish"])


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except Exception:
        sys.exit("Release alert check or delivery not confirmed")
