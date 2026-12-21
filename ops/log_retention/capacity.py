"""Sample the PostgreSQL filesystem and report alert transitions to journald and Telegram."""

import json
import os
import shutil
import sys
import time
from pathlib import Path

DAY = 86400
GIB = 1024 ** 3


def assess(samples, now, total, free):
    history = [[t, f] for t, f in samples if 0 < now - t <= 7 * DAY]
    history.append([now, free])
    elapsed = now - history[0][0]
    growth = history[0][1] - free
    remaining = None
    if elapsed >= 3 * DAY and growth > 0:
        remaining = free * elapsed / growth / DAY
    pct = 100 * (total - free) / total
    for level, gib, days in ((95, 2, 2), (85, 5, 7), (70, 10, 14)):
        if pct >= level or free <= gib * GIB or (remaining is not None and remaining <= days):
            break
    else:
        level = 0
    return dict(samples=history, level=level, percent=round(pct, 2),
                free_gib=round(free / GIB, 2), days_left=remaining)


def report(path, disk, credentials, notify):
    device = disk.stat().st_dev
    total, _, free = shutil.disk_usage(disk)
    old = json.loads(path.read_text()) if path.exists() else {}
    delivered = old.get("delivered", 0)
    if (old.get("device"), old.get("total")) != (device, total):
        old = {}
    state = assess(old.get("samples", []), int(time.time()), total, free)
    state.update(device=device, total=total)
    if state["level"] != old.get("level", 0):
        priority = {95: 2, 85: 3, 70: 4, 0: 5}[state["level"]]
        print(f"<{priority}>PostgreSQL disk", json.dumps(
            {k: v for k, v in state.items() if k != "samples"}), flush=True)
    if state["level"] != delivered:
        title = {95: "🔴 紧急", 85: "🟠 高风险", 70: "🟡 预警", 0: "🟢 已恢复"}[state["level"]]
        days = state["days_left"]
        forecast = "暂无耗尽预测" if days is None else f"按近期净增长预计 {days:.1f} 天后耗尽"
        message = (f"星织数据库磁盘 · {title}\n"
                   f"已用 {state['percent']:.2f}% · 剩余 {state['free_gib']:.2f} GiB\n{forecast}")
        try:
            notify(credentials, message)
        except Exception as error:
            # Never journal a transport exception containing a bot URL.
            print("Telegram delivery failed:", type(error).__name__, file=sys.stderr)
        else:
            delivered = state["level"]
    state["delivered"] = delivered
    temp = path.with_suffix(".tmp")
    temp.write_text(json.dumps(state))
    temp.replace(path)

    return delivered == state["level"]


if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    from release_alert import notify

    if not report(Path(os.environ["STATE_DIRECTORY"]) / "capacity.json",
                  Path(os.environ["PG_VOLUME"]),
                  Path(os.environ["CREDENTIALS_DIRECTORY"]), notify):
        sys.exit(1)
