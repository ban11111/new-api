"""Single-host, read-only prepaid balance sampler. No inference or payment endpoints."""
import argparse
import http.client
import json
import math
import os
from pathlib import Path
import subprocess
import time
import urllib.parse as url

ROOT = Path('/opt/xingzhi')
STATE = Path('/var/lib/starlace-balance/history.json')
# Designated account key, exact origin, display unit, minimum operating reserve.
SOURCES = {
    '云趣': (5, 'yunquapi.com', '元', 12),
    'Kumo': (4, 'kumoapi.com', 'Credits', 4),
    'TNT': (10, 'tntapi.com', '额度', 2),
    'Sixoner': (None, 'sixoner.ai', '额度', 12),
    '磐石': (50, 'api.panshiapi.com', '额度', 6),
    '创想': (37, 'direct-vapi.chuangxiangai.asia', '额度', 40),
    'TeamoRouter': (None, 'api.teamorouter.com', 'USD', 2),
    'AIGO': (None, 'api.aigo0.com', 'USD', 5),
    'ccCode': (None, 'direct.cccode.pro', '额度', 6),
    'AiAnd': (3, 'api.aiand.com', 'USD', 5),
}

# Only account balances qualify. AIGO also has individual key quotas.
WALLETS = {
    'AIGO': (55, 'USD', '/v1/usage', 'balance', (55,)),
    'ccCode': (28, 'CNY', '/v1/usage', 'balance', (28, 29)),
    'Sixoner': (23, 'CNY', '/v1/usage', 'balance', (23, 26, 27, 48, 51)),
    'TeamoRouter': (61, 'USD', '/v1/billing/balance', 'balance.value', (61, 62)),
}


def wallet_amount(name):
    owner, currency, path, field, members = WALLETS[name]
    origin = 'https://' + SOURCES[name][1]
    ids = ','.join(map(str, members))
    # All SQL substitutions are fixed constants from the local allowlist.
    raw = read_db(f"""SELECT w.amount FROM balance_wallets w
        JOIN channels c ON c.balance_wallet_id=w.id AND c.id IN ({ids})
        WHERE w.owner_id={owner} AND w.currency='{currency}' AND w.refresh_minutes=10
          AND w.endpoint='{origin}{path}' AND w.mode='custom'
          AND w.field='{field}' AND w.last_error=''
          AND c.base_url='{origin}'
          AND extract(epoch from now()) - w.checked_at BETWEEN 0 AND 900
        GROUP BY w.id,w.amount
        HAVING count(*)={len(members)} AND bool_or(c.status=1)
           AND ({name == "Sixoner"} OR count(distinct c.key)=1)""")
    amount = float(raw)
    if not math.isfinite(amount):
        raise ValueError
    return amount


def database_env():
    line = next(x for x in (ROOT / 'db.env').read_text().splitlines() if x.startswith('SQL_DSN='))
    p = url.urlsplit(line.split('=', 1)[1].strip('"'))
    env = dict(PGHOST=p.hostname, PGPORT=str(p.port or 5432), PGDATABASE=p.path[1:],
               PGUSER=url.unquote(p.username), PGPASSWORD=url.unquote(p.password),
               PGCONNECT_TIMEOUT='5', PGOPTIONS='-c default_transaction_read_only=on -c statement_timeout=5000')
    env['PGSSLMODE'] = url.parse_qs(p.query).get('sslmode', ['prefer'])[0]
    return env


def read_db(query):
    return subprocess.check_output(['/usr/bin/psql', '-XAtw', '-v', 'ON_ERROR_STOP=1', '-c', query],
                                   env=database_env(), stderr=subprocess.DEVNULL, timeout=12)


def managed_origins():
    query = "SELECT origin FROM inventory_platforms WHERE mode = 'live'"
    return set(read_db(query).decode().splitlines())


def keys():
    ids = ','.join(str(row[0]) for row in SOURCES.values() if row[0] is not None)
    query = f"""SELECT json_build_array(id, base_url, "key") FROM channels
                WHERE status=1 AND id IN ({ids})"""
    raw = read_db(query)
    return {(i, origin.rstrip('/')): key for i, origin, key in map(json.loads, raw.splitlines())}


def request(host, path, key=None, form=None):
    conn = http.client.HTTPSConnection(host, timeout=8)
    try:
        headers = {'Authorization': 'Bearer ' + key} if key else {}
        if form:
            headers['Content-Type'] = 'application/x-www-form-urlencoded'
        conn.request('POST' if form else 'GET', path, url.urlencode(form) if form else None, headers)
        response = conn.getresponse()
        if response.status != 200:
            raise ValueError('unavailable')
        return json.loads(response.read(262144))
    finally:
        conn.close()


def balance(host, key):
    if host == 'yunquapi.com':
        data = request(host, '/api/usage/token/', key)
        status = request(host, '/api/status')['data']
        if not data['code'] or status['quota_display_type'] != 'CNY' or min(status['quota_per_unit'], status['usd_exchange_rate']) <= 0:
            raise ValueError
        value = data['data']['user_quota']['total_available'] / status['quota_per_unit'] * status['usd_exchange_rate']
    elif host == 'api.aiand.com':
        data = request(host, '/billing/balance', key)
        if data['currency'].lower() != 'usd':
            raise ValueError
        value = data['balance']
    else:
        data = request(host, '/v1/usage', key)
        if data.get('subscription') is not None or data.get('isValid') is False or data.get('is_valid') is False:
            raise ValueError
        value = data.get('balance')
        if value is None:
            value = data['remaining']
    if isinstance(value, bool) or not math.isfinite(float(value)):
        raise ValueError
    return float(value)


def evaluate(state, now, amount, floor):
    if amount is None:
        state['miss'] = state.get('miss', 0) + 1
        return ('未知' if state['miss'] >= 3 else None), ''
    state['miss'] = 0
    history = state.setdefault('samples', [])
    history.append([now, amount])
    history[:] = [point for point in history if 0 <= now - point[0] <= 7 * 86400]

    # Sum downward movements only. Never infer negative consumption from a refill.
    hour = day = week = 0
    for (start, old), (end, new) in zip(history, history[1:]):
        delta = max(0, old - new)
        week += delta
        if now - end < 86400:
            day += delta
        if now - end < 3600 and end - start <= 1800:
            hour += delta
    daily = max(day, week / max(1, (now - history[0][0]) / 86400))
    warning = max(floor, daily * 3, hour * 6)
    urgent = max(floor / 2, daily, hour * 2)
    level = '耗尽' if amount <= 0 else '紧急' if amount <= urgent else '偏低' if amount <= warning else '正常'
    if level == '正常' and state.get('sent') in ('偏低', '紧急', '耗尽') and amount < warning * 1.1:
        return None, ''
    return level, f'近 1 小时 {hour:.3f} · 日耗估算 {daily:.3f}\n预警线 {warning:.2f} · 紧急线 {urgent:.2f}'


def notify(text):
    token, chat = json.loads((ROOT / 'email-auth/text-alert.json').read_text())
    if not str(chat).startswith('-') or not token or any(c in token for c in '/?#'):
        raise ValueError
    form = {"chat_id": chat, "text": text}
    try:
        topic = json.loads((ROOT / "email-auth/text-alert.json.topic").read_text())
    except FileNotFoundError:
        pass
    else:
        group, thread = topic["chat_id"], topic["message_thread_id"]
        if type(group) is not int or group >= 0 or type(thread) is not int or thread <= 0:
            raise ValueError("Invalid alert topic")
        form.update(chat_id=group, message_thread_id=thread)
    response = request('api.telegram.org', '/bot' + token + '/sendMessage', form=form)
    if response.get('ok') is not True:
        raise ValueError
    if "message_thread_id" in form and (
        response["result"]["chat"]["id"] != form["chat_id"]
        or response["result"].get("message_thread_id") != form["message_thread_id"]
    ):
        raise ValueError("Unexpected Telegram destination")


def check(state, name, amount, now, send):
    _, _, unit, floor = SOURCES[name]
    level, detail = evaluate(state, now, amount, floor)
    if level is None:
        return
    previous = state.get('sent', '正常')
    if level == previous:
        if level == '正常' or now - state['at'] < (21600 if level == '偏低' else 3600):
            return
    if level == '未知':
        message = f'🟠 {name} 余额查询失败\n连续 {state["miss"]} 次未读到余额\n请核查账户接口与分组权限'
    else:
        icon = {'正常': '🟢', '偏低': '🟡', '紧急': '🟠', '耗尽': '🔴'}[level]
        message = f'{icon} {name} 余额{level} · 剩余 {amount:.3f} {unit}\n{detail}'
        if level != '正常':
            message += '\n请核对备用渠道和剩余额度' if name == 'AiAnd' else '\n请核对账户余额和补充额度安排'
    send(message)
    state.update(sent=level, at=now)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--run', action='store_true', help='persist samples and send alerts')
    active = parser.parse_args().run
    history = json.loads(STATE.read_text()) if STATE.exists() else {}
    try:
        credentials = keys()
    except Exception:
        credentials = {}
    failures = 0
    # Old deployments have no inventory tables. Enable only after migration.
    takeover = (ROOT / 'inventory-enabled').exists()
    managed = managed_origins() if takeover else set()
    for name, (channel, host, unit, _) in SOURCES.items():
        origin = 'https://' + host
        if origin in managed:
            continue
        try:
            amount = wallet_amount(name) if name in WALLETS else balance(host, credentials[channel, 'https://' + host])
        except Exception:
            amount = None
            failures += 1
        state = history.setdefault(name, {})
        try:
            if active and takeover and origin in managed_origins():
                continue
            check(state, name, amount, int(time.time()), notify if active else print)
        except Exception:
            print(name, 'alert delivery failed', flush=True)
            failures += 1
        print(name, 'ok' if amount is not None else 'unavailable', len(state.get('samples', [])), flush=True)
    if active:
        tmp = STATE.with_suffix('.tmp')
        tmp.write_text(json.dumps(history, allow_nan=False))
        tmp.replace(STATE)
    return int(failures > 0)


if __name__ == '__main__':
    raise SystemExit(main())
