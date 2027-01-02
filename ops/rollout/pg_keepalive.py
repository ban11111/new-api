"""Maintain outbound keepalives without restarting the shared PostgreSQL relay."""
import ctypes
import errno
import os
from pathlib import Path
import socket
import subprocess

UNIT = "xz-data-pg.service"
PEERS = {(host, 15432) for host in ("127.0.0.1", "10.79.44.1", "10.79.44.2", "10.79.44.3")}
PEERS.add(("127.0.0.1", 25435))
OPTIONS = ((socket.IPPROTO_TCP, getattr(socket, "TCP_KEEPIDLE", None), 30),
           (socket.IPPROTO_TCP, getattr(socket, "TCP_KEEPINTVL", None), 10),
           (socket.IPPROTO_TCP, getattr(socket, "TCP_KEEPCNT", None), 3),
           (socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1))


def protect(conn):
    if conn.family != socket.AF_INET or conn.type != socket.SOCK_STREAM or conn.getpeername() not in PEERS:
        return False
    for level, option, value in OPTIONS:
        if conn.getsockopt(level, option) != value:
            conn.setsockopt(level, option, value)
            if conn.getsockopt(level, option) != value:
                raise RuntimeError("keepalive verification failed")
    return True


def main():
    if os.uname().machine != "x86_64" or os.geteuid() != 0:
        raise RuntimeError("requires Linux amd64 root")
    pid = int(subprocess.check_output(["systemctl", "show", "-p", "MainPID", "--value", UNIT]))
    if not pid:
        return  # socket activated, no active proxy
    root = Path("/proc") / str(pid)
    pidfd = os.pidfd_open(pid)
    try:
        if (os.readlink(root / "exe") != "/usr/lib/systemd/systemd-socket-proxyd"
                or (root / "cgroup").read_text().strip() != f"0::/system.slice/{UNIT}"):
            raise RuntimeError("unexpected PostgreSQL relay")
        libc = ctypes.CDLL(None, use_errno=True)
        checked = 0
        for entry in (root / "fd").iterdir():
            try:
                if not os.readlink(entry).startswith("socket:"):
                    continue
                # pidfd_getfd on Linux amd64. The pinned process and duplicated
                # descriptor prevent PID/fd reuse between inspection and update.
                fd = libc.syscall(438, pidfd, int(entry.name), 0)
                if fd < 0:
                    raise OSError(ctypes.get_errno(), "cannot inspect proxy socket")
                try:
                    with socket.socket(fileno=fd) as conn:
                        fd = -1
                        checked += protect(conn)
                finally:
                    if fd >= 0:
                        os.close(fd)
            except OSError as exc:
                if exc.errno not in (errno.ENOENT, errno.EBADF, errno.ENOTCONN, errno.ENOTSOCK, errno.ECONNRESET):
                    raise
        print("PostgreSQL outbound sockets verified", checked)
    finally:
        os.close(pidfd)


if __name__ == "__main__":
    main()
