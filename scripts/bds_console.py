"""Run bedrock_server.exe with a TCP command port (127.0.0.1:19999) feeding its stdin; output -> bds/console.log."""
import socket, subprocess, sys, threading, os
root = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "bds")
log = open(os.path.join(root, "console.log"), "ab", buffering=0)
proc = subprocess.Popen([os.path.join(root, "bedrock_server.exe")], cwd=root,
                        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
def pump():
    for line in proc.stdout:
        log.write(line)
threading.Thread(target=pump, daemon=True).start()
srv = socket.socket(); srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("127.0.0.1", 19999)); srv.listen(4); srv.settimeout(1.0)
while proc.poll() is None:
    try:
        c, _ = srv.accept()
    except socket.timeout:
        continue
    data = c.recv(65536); c.close()
    for cmd in data.decode("utf-8", "replace").splitlines():
        if cmd.strip():
            log.write(b"> " + cmd.encode() + b"\n")
            proc.stdin.write(cmd.encode() + b"\n"); proc.stdin.flush()
sys.exit(proc.returncode or 0)
