"""Patroni advertises its mesh IP on 18008. Its actual REST API stays on loopback."""
import sys

MESH = {"vps": "10.79.44.1", "vps-contabo": "10.79.44.2", "vps-1": "10.79.44.3"}


def render(node):
    local = MESH[node]
    sources = " ".join(ip for name, ip in MESH.items() if name != node)
    return f"""global
  maxconn 32
defaults
  mode http
  timeout connect 300ms
  timeout client 2s
  timeout server 1500ms
  timeout http-request 1s
  option httpclose
listen peer_status
  bind {local}:18008
  http-request deny unless {{ src {sources} }} {{ method GET }} {{ url -m str /patroni }}
  http-request deny if {{ req.hdr_cnt(transfer-encoding) gt 0 }} or {{ req.hdr_cnt(upgrade) gt 0 }}
  http-request deny if {{ req.hdr_val(content-length) gt 0 }}
  http-request set-uri /patroni
  http-request set-header Host 127.0.0.1:8008
  http-request del-header Authorization
  http-request del-header Cookie
  server local 127.0.0.1:8008
"""


if __name__ == "__main__":
    print(render(sys.argv[1]), end="")
