#!/bin/sh
# usage: bdscmd.sh "command" ["command"...]  — sends lines to the BDS console wrapper
printf '%s\n' "$@" | python -c "import socket,sys;s=socket.create_connection(('127.0.0.1',19999));s.sendall(sys.stdin.buffer.read());s.close()"
