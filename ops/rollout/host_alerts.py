"""Presentation and recovery rules for the two standalone system monitors."""


def evaluate(old, sample):
    if sample is None:
        message = "" if old.get("down") else "🔴 Redis 采集失败 · vps-1\n请检查服务连接与采集权限"
        return dict(old, down=True), message
    pct, count, run, durable = sample
    prev = old.get("level", 0)
    current = max([0] + [v for v in (70, 85, 95) if pct >= v - (3 if prev >= v else 0)])
    previous_count = old.get("count", count) if old.get("run", run) == run else 0
    rejected = count > previous_count
    notes = []
    if rejected and not old.get("oom"):
        notes.append("🔴 Redis 内存不足，出现拒写\n请核查内存上限与写入失败情况")
    if durable != old.get("aof", True):
        notes.append("🟢 Redis AOF 写入恢复" if durable else "🔴 Redis 持久化异常\n请检查 AOF 写入与磁盘空间")
    if current != prev:
        notes.append({
            0: "🟢 Redis 内存回到安全区间",
            70: "🟡 Redis 内存预警 · 70% 档",
            85: "🟠 Redis 内存偏高 · 85% 档",
            95: "🔴 Redis 内存紧急 · 95% 档",
        }[current])
    if old.get("down"):
        notes.append("🟢 Redis 指标采集恢复")
    if not rejected and old.get("oom"):
        notes.append("本轮未检测到新增内存拒写")
    if notes:
        notes.append(f"vps-1 · 内存使用率 {pct:.2f}%")
        if current and current != prev:
            notes.append("请检查内存增长及大键占用")
    state = dict(level=current, aof=durable, oom=rejected, count=count, run=run)
    return state, "\n".join(notes)


def advance(s, obs, stamp, up=True):
    for key, match, limit in (
        ("bad", obs != "ok", 3), ("good", obs == "ok", 2),
        ("public", obs == "wg", 2), ("both", obs == "host", 3),
        ("site_good", up, 2), ("site_bad", not up, 3),
    ):
        s[key] = min(limit, s.get(key, 0) + 1) if match else 0
    old = new = s.get("status", "ok")
    if s["good"] == 2:
        new = "ok"
    elif s["both"] == 3:
        new = "host"
    elif s["bad"] == 3 and (old == "ok" or s["public"] == 2):
        new = "wg"
    notes = []
    if s["site_bad"] == 3 and not s.get("site_down"):
        notes.append("🔴 主站公网探测异常\nstarlace-ai.com/api/status 连续 3 次失败\n请检查公网、Tunnel 和网关")
        s["site_down"] = True
    if s["site_good"] == 2 and s.get("site_down"):
        notes.append("🟢 主站公网探测恢复\n连续 2 次检查通过")
        s["site_down"] = False
    if old != new:
        s["status"] = new
        notes.append({
            "ok": "🟢 vps-1 内网恢复\n连续 2 次检查通过",
            "wg": "🟠 vps-1 内网探测失败\n请检查 WireGuard 和防火墙",
            "host": "🔴 vps-1 内外网探测均失败\n请检查主机电源和网络",
        }[new])
    if notes:
        queue = s.setdefault("queue", [])
        queue.append("\n".join(notes) + "\n探测端 vps · " + stamp)
        if len(queue) > 12:
            del queue[1]
    return s
