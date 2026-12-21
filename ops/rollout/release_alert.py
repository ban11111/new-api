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


def incident(state, last_ok, now, timer_active, failed):
    event = state["events"][-1][1]
    if state["frozen"]:
        if event.startswith("rolled back "):
            return "已自动回滚，发布队列已冻结"
        if event.startswith("fault "):
            return "健康检查失败，回滚尚未确认"
        return "发布队列已冻结，请核查"
    if not timer_active:
        return "自动巡检定时器已停止"
    if now - last_ok > 360:
        return "超过 6 分钟未完成巡检"
    if failed:
        return "巡检失败，请核查发布锁和节点连接"
    if event == "waiting for capacity":
        return "资源不足，正在等待发布"
    return ""


def notify(credentials, message):
    token, chat = json.loads((credentials / "telegram").read_text())
    conn = http.client.HTTPSConnection("api.telegram.org", timeout=10)
    try:
        payload = json.dumps({"chat_id": chat, "text": message}).encode()
        conn.request("POST", "/bot" + token + "/sendMessage", payload,
                     {"Content-Type": "application/json"})
        response = conn.getresponse()
        if response.status != 200:
            raise RuntimeError("Telegram delivery failed")
        data = json.load(response)
        if not data.get("ok") or not data["result"]["message_id"]:
            raise RuntimeError("Telegram response unconfirmed")
    finally:
        conn.close()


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
    timer = subprocess.check_output(
        ["systemctl", "show", "xingzhi-release.timer", "-p", "ActiveState", "--value"],
        text=True, timeout=5,
    ).strip()
    result = subprocess.check_output(
        ["systemctl", "show", "xingzhi-release.service", "-p", "Result", "--value"],
        text=True, timeout=5,
    ).strip()
    last_ok = int((credentials / "last-ok").read_text().split()[0])
    issue = incident(state, last_ok, now, timer == "active", result != "success")
    old = json.loads(record.read_text()) if record.exists() else {}
    if not issue and not old.get("issue"):
        return
    if issue == old.get("issue") and version == old.get("version") and now - old["at"] < 1800:
        return
    title = issue or "巡检已恢复，发布队列未冻结"
    notify(credentials, f"星织发布 · {title}\n记录版本 {version}\n北京时间 {stamp}")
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
