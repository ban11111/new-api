#!/bin/sh
# Never open the device. Opening an idle watchdog starts its countdown.
set -eu
sys=/sys/class/watchdog/watchdog0
test "$(readlink -f "$sys")" = /sys/devices/virtual/watchdog/watchdog0
test "$(cat "$sys/identity")" = "Software Watchdog"
test "$(cat "$sys/nowayout")" = 0
test "$(cat "$sys/state")" = inactive
test "$(stat -c '%U:%G:%a' /dev/watchdog0)" = root:xz-watchdog:660
test -c /dev/watchdog0 && test ! -L /dev/watchdog0 || exit 1
test -r /dev/watchdog0
test -w /dev/watchdog0
test ! -w /dev/watchdog
