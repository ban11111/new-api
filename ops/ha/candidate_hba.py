"""Render a private candidate HBA without installing or reloading anything."""

import ipaddress
import sys


def render(peer, auxiliary):
    addresses = [ipaddress.IPv4Address(addr) for addr in (peer, auxiliary)]
    if len(set(addresses)) != 2 or any(not addr.is_private or addr.is_loopback or addr.is_link_local
                                       or addr.is_reserved or addr.is_unspecified for addr in addresses):
        raise ValueError("two distinct private replication peers required")
    rules = ["local all postgres peer map=standby_local"]
    for addr in addresses:
        rules.append(f"hostssl replication starlace_stream {addr}/32 scram-sha-256")
    for addr in ("127.0.0.1", *addresses):
        rules.append(f"host new_api new_api {addr}/32 scram-sha-256")
        rules.append(f"hostssl fde fde_dashboard {addr}/32 scram-sha-256")
        if addr != addresses[1]:
            rules.append(f"host fde fde_app {addr}/32 scram-sha-256")
    rules.extend(["host replication all all reject", "host all all all reject"])
    return "\n".join(rules) + "\n"


if __name__ == "__main__":
    print(render(*sys.argv[1:]), end="")
