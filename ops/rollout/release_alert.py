"""Read systemd snapshots only. Telegram failures never affect the release job."""

import datetime
import http.client
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path


def incident(state, last_ok, now, timer_active, failed, code=0):
    event = state["events"][-1][1]
    if state["frozen"]:
        for _, item in reversed(state["events"]):
            if item.startswith("rolled back "):
                return "🟠 已自动回滚，发布队列已冻结\n请核对失败版本和双机状态，再恢复发布"
            if item.startswith("fault "):
                return "🔴 健康检查失败，回滚尚未确认\n队列已冻结，请核查双机当前流量去向"
            if item.startswith(("live ", "operator resumed")):
                break
        return "🔴 发布队列已冻结\n请核查双机版本与入口分流，确认后再恢复"
    if not timer_active:
        return "🔴 自动巡检定时器已停止\n请检查主节点的 xingzhi-release.timer"
    if now - last_ok > 360:
        return "🔴 超过 6 分钟未完成巡检\n请检查主节点任务、发布锁和节点连接"
    if failed and code != 50:
        if code in (46, 47):
            host = "vps-1" if code == 46 else "vps"
            return f"🟡 连续多轮巡检遇到发布锁占用 · 本轮 {host}\n请检查发布进度和持锁进程"
        if code in (48, 49):
            host = "vps-1" if code == 48 else "vps"
            return f"🟡 回滚备用实例核验失败 · {host}\n请查看 xingzhi-release.service 日志中的失败原因"
        if code == 44:
            return "🔴 后台 Worker 未通过检查 · vps-1\n请核对进程、心跳及发布版本，避免并行启动"
        if code == 45:
            return "🟠 运营告警送达未确认\n消息已保留，请核对 Telegram 记录后再处理"
        if code == 43:
            return "🟡 发布巡检受限 · HTTP 429\n未确认入口健康，约 90 秒后重试"
        host = {41: "vps-1", 42: "vps"}.get(code)
        cause = f"{host} 发布锁未确认" if host else "请核查发布锁和节点连接"
        return f"🟡 本轮巡检失败 · {cause}\n约 90 秒后自动重试，持续失败请检查巡检日志"
    if event == "waiting for capacity":
        return "🟡 资源不足，正在等待发布\n当前版本继续服务，资源恢复后自动重试"
    return ""


def notify(credentials, message):
    token, chat = json.loads((credentials / "telegram").read_text())
    form = {"chat_id": chat, "text": message}
    try:
        topic = json.loads((credentials / "telegram.topic").read_text())
    except FileNotFoundError:
        pass
    else:
        group, thread = topic["chat_id"], topic["message_thread_id"]
        if type(group) is not int or group >= 0 or type(thread) is not int or thread <= 0:
            raise ValueError("Invalid alert topic")
        form.update(chat_id=group, message_thread_id=thread)
    conn = http.client.HTTPSConnection("api.telegram.org", timeout=10)
    try:
        payload = json.dumps(form).encode()
        conn.request("POST", "/bot" + token + "/sendMessage", payload,
                     {"Content-Type": "application/json"})
        response = conn.getresponse()
        if response.status != 200:
            raise RuntimeError("Telegram delivery failed")
        data = json.load(response)
        if not data.get("ok") or not data["result"]["message_id"]:
            raise RuntimeError("Telegram response unconfirmed")
        if "message_thread_id" in form and (
            data["result"]["chat"]["id"] != form["chat_id"]
            or data["result"].get("message_thread_id") != form["message_thread_id"]
        ):
            raise RuntimeError("Unexpected Telegram destination")
    finally:
        conn.close()


def check_drains(credentials, record, state, now, stamp):
    # The journal is append-only. A live event commits both route switches.
    # A failed candidate may roll back before it ever became live.
    live = previous = None
    starts = {}
    completed = set()
    for at, event in state["events"]:
        if event.startswith(("baseline ", "live ")):
            if live:
                starts[live] = at
            previous, live = live, event.split()[1]
        elif event.startswith("rolled back "):
            failed = event.split()[2]
            if failed == live:
                live, previous = previous, None
            starts[failed] = at
        elif event.startswith("retired ") and not event.startswith("retired node "):
            sha = event.split()[1]
            completed.add((sha, starts.pop(sha, None)))

    old = json.loads(record.read_text()) if record.exists() else {}
    pending = {}
    messages = []
    for sha, notice in old.items():
        if (sha, notice["start"]) in completed:
            messages.append(f"🟢 旧版本已排空，双机实例均已停止\n{notice['version']}")
    for release in state.get("retired", []):
        if release.get("baseline"):
            continue
        sha, version = release["sha"], release["version"]
        if not re.fullmatch(r"v\d+\.\d+\.\d+-\d{8}-[0-9a-f]{8}", version):
            raise ValueError("invalid retired version")
        start = starts[sha]
        done = state.get("retirement", {}).get(sha, [])
        hosts = [host for i, host in enumerate(("vps-1", "vps")) if i not in done]
        notice = old.get(sha)
        if notice and notice["start"] == start:
            pending[sha] = notice
            if now - notice["at"] < 3600:
                continue
        if now - start < 1800 or not hosts:
            continue
        minutes = (now - start) // 60
        messages.append(f"🟡 旧版本排空已等待 {minutes} 分钟\n{version}\n"
                        f"尚未确认停止的节点 · {'、'.join(hosts)}")
        pending[sha] = dict(start=start, at=now, version=version)

    # One delivery per scan; never acknowledge a failed send. A version
    # promoted back to live loses its timer without a false recovery.
    if messages:
        notify(credentials, "\n\n".join(messages) + f"\n北京时间 {stamp}")
    if pending != old:
        tmp = record.with_suffix(".new")
        tmp.write_text(json.dumps(pending))
        tmp.replace(record)


def check(credentials, record, now, test=False):
    state = json.loads((credentials / "journal").read_text())
    version = state["live"]["version"]
    if not re.fullmatch(r"v\d+\.\d+\.\d+-\d{8}-[0-9a-f]{8}", version):
        raise ValueError("invalid release version")
    zone = datetime.timezone(datetime.timedelta(hours=8))
    stamp = datetime.datetime.fromtimestamp(now, zone).strftime("%Y-%m-%d %H:%M:%S")
    if test:
        notify(credentials, f"星织发布 · 告警通道测试（无需处理）\n{version}\n北京时间 {stamp}")
        return
    try:
        check_release(credentials, record, state, now, stamp)
    finally:
        check_drains(credentials, record.with_name("drains.json"), state, now, stamp)


def check_release(credentials, record, state, now, stamp):
    version = state["live"]["version"]
    timer = subprocess.check_output(
        ["systemctl", "show", "xingzhi-release.timer", "-p", "ActiveState", "--value"],
        text=True, timeout=5,
    ).strip()
    properties = subprocess.check_output(
        ["systemctl", "show", "xingzhi-release.service", "-p", "Result",
         "-p", "ActiveState", "-p", "ExecMainStatus"], text=True, timeout=5,
    )
    service = dict(line.split("=", 1) for line in properties.splitlines() if "=" in line)
    last, sha = (credentials / "last-ok").read_text().split()
    running = service["ActiveState"] not in ("inactive", "failed")
    failed = not running and (service["Result"] != "success" or service["ActiveState"] == "failed")
    issue = incident(state, int(last), now, timer == "active", failed,
                     int(service["ExecMainStatus"]))
    old = json.loads(record.read_text()) if record.exists() else {}
    if not issue:
        # Result resets at startup. Require proof *after* the last notification,
        # for the same live commit, with a completed, successful oneshot.
        if (not old.get("issue") or running or failed or int(last) <= old["at"]
                or sha != state["live"]["sha"] or state.get("running")):
            return
    if issue == old.get("issue") and version == old.get("version") and now - old["at"] < 1800:
        return
    title = issue or "🟢 巡检已恢复，双节点已核验\n发布队列未冻结"
    notify(credentials, f"{title}\n发布记录 · {version}\n北京时间 {stamp}")
    tmp = record.with_suffix(".new")
    tmp.write_text(json.dumps(dict(issue=issue, version=version, at=now)))
    tmp.replace(record)
    print("Release notification delivered")


if __name__ == "__main__":
    try:
        check(Path(os.environ["CREDENTIALS_DIRECTORY"]),
              Path(os.environ["STATE_DIRECTORY"]) / "notice.json",
              int(time.time()), sys.argv[1:] == ["--test"])
    except Exception as error:
        # Transport exceptions may contain the bot URL. Never log their contents.
        sys.exit("Release notification check failed: " + type(error).__name__)
