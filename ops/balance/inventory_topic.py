"""Provision the inventory thread once using the worker's private destination file."""
import argparse
import json
import os
from pathlib import Path

from monitor import request


def provision(destination):
    token, chat = json.loads(destination.read_text())
    if not token or any(c in token for c in '/?#') or not isinstance(chat, str) or int(chat) >= 0:
        raise ValueError("invalid destination")
    endpoint = '/bot' + token + '/'
    group = request('api.telegram.org', endpoint + 'getChat', form={'chat_id': chat})
    details = group.get('result', {})
    if not group.get('ok') or details.get('id') != int(chat) or details.get('title') != '星织' or not details.get('is_forum'):
        raise ValueError("unexpected group")
    # Reserve before POST. On ambiguous results leave the empty file in place
    # to prevent a second execution from creating a duplicate topic.
    output = Path(str(destination) + '.topic')
    with os.fdopen(os.open(output, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w') as f:
        response = request('api.telegram.org', endpoint + 'createForumTopic',
                           form={'chat_id': chat, 'name': '库存告警'})
        topic = response.get('result', {})
        thread = topic.get('message_thread_id')
        if not response.get('ok') or topic.get('name') != '库存告警' or type(thread) is not int or thread <= 0:
            raise ValueError("unknown topic")
        json.dump({'chat_id': int(chat), 'message_thread_id': thread}, f)
        f.flush()
        os.fsync(f.fileno())


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--create', required=True, type=Path, metavar='INVENTORY_ALERT_FILE')
    try:
        provision(parser.parse_args().create)
    except Exception:
        raise SystemExit('Verify the group, existing topics and destination files before retrying.') from None
