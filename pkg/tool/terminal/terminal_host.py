"""A detached SSH PTY and a one-request bridge. Only open creates a shell."""
import base64
import fcntl
import json
import os
import pty
import re
import select
import shutil
import signal
import socket
import struct
import subprocess
import sys
import time
import termios


def resize(master, request):
    size = struct.pack("HHHH", request["Rows"], request["Cols"], 0, 0)
    fcntl.ioctl(master, termios.TIOCSWINSZ, size)


def store(info):
    with open("state.new", "w") as out:
        json.dump(info, out)
    os.replace("state.new", "state")


def read_output(master, log):
    data = os.read(master, 65536)
    if not data:
        raise EOFError()
    log.write(data)


def write_input(master, log, request):
    data = memoryview(request.get("Input", "").encode())
    start = 0
    for end in [*request.get("Pauses", []), len(data)]:
        # Drain echo while sending large pastes, even with a slow consumer.
        while start < end:
            readable, writable, _ = select.select([master], [master], [])
            if readable:
                read_output(master, log)
            if writable:
                start += os.write(master, data[start:min(start + 1024, end)])
        if end != len(data):
            time.sleep(0.1)


def serve(ready, initial):
    os.setsid()
    with open(os.devnull, "r+b", buffering=0) as null:
        for fd in range(3):
            os.dup2(null.fileno(), fd)
    os.chdir(initial["Cwd"])
    pid, master = pty.fork()
    if pid == 0:
        os.environ["TERM"] = "xterm-256color"
        shell = os.environ.get("SHELL") or "/bin/sh"
        os.execl(shell, shell, "-i")
    os.chdir(folder)
    resize(master, initial)
    listener = socket.socket(socket.AF_UNIX)
    listener.bind("control")
    listener.listen()
    accepted = set()
    log = open("output", "wb", buffering=0)
    if initial.get("Input"):
        deadline = time.monotonic() + 5
        settle = deadline
        while min(settle, deadline) > time.monotonic():
            if not select.select([master], [], [], max(0, min(settle, deadline) - time.monotonic()))[0]:
                break
            read_output(master, log)
            settle = time.monotonic() + 0.15
    os.write(ready, b"1")
    os.close(ready)
    closing = False
    while not closing:
        readable, _, _ = select.select([master, listener], [], [])
        if master in readable:
            try:
                read_output(master, log)
            except (EOFError, OSError):
                break
        if listener not in readable:
            continue
        peer, _ = listener.accept()
        with peer:
            try:
                request = json.loads(peer.makefile("rb").readline())
                key = request["Key"]
                op = request["Op"]
                result = {"Running": True}
                foreground = os.tcgetpgrp(master)
                if foreground != pid:
                    try:
                        with open("/proc/%d/comm" % foreground) as name:
                            result["Foreground"] = name.read().strip()
                    except OSError:
                        try:
                            path = subprocess.check_output(["ps", "-p", str(foreground), "-o", "comm="], text=True)
                            result["Foreground"] = os.path.basename(path.strip())
                        except (OSError, subprocess.CalledProcessError):
                            result["ForegroundUnknown"] = True
                if op == "close":
                    closing = True
                    for group in {foreground, pid}:
                        if group > 0:
                            try:
                                os.killpg(group, signal.SIGKILL)
                            except ProcessLookupError:
                                pass
                elif op in ("open", "send", "resize") and key not in accepted:
                    resize(master, request)
                    write_input(master, log, request)
                    if key:
                        accepted.add(key)
                result["Accepted"] = key in accepted
                peer.sendall(json.dumps(result).encode())
            except (EOFError, OSError, ValueError):
                pass
    os.close(master)
    _, status = os.waitpid(pid, 0)
    info = {"accepted": list(accepted)}
    if os.WIFEXITED(status):
        info["ExitCode"] = os.WEXITSTATUS(status)
    if not closing:
        store(info)
    listener.close()
    log.close()


def exchange(request):
    if request["Op"] == "open" and not os.path.exists(folder):
        if not os.path.isdir(request["Cwd"]):
            raise ValueError("working directory does not exist")
        os.makedirs(folder, mode=0o700)
        reader, writer = os.pipe()
        if os.fork() == 0:
            os.close(reader)
            try:
                serve(writer, request)
            finally:
                os._exit(0)
        os.close(writer)
        if not os.read(reader, 1):
            raise ValueError("failed to start remote PTY")
        os.close(reader)
    if not os.path.isdir(folder):
        return {"Running": False}
    os.chdir(folder)
    try:
        with socket.socket(socket.AF_UNIX) as peer:
            peer.connect("control")
            peer.sendall(json.dumps(request).encode() + b"\n")
            response = json.load(peer.makefile("rb"))
    except (FileNotFoundError, ConnectionRefusedError):
        response = {"Running": False}
        if os.path.exists("state"):
            with open("state") as file:
                info = json.load(file)
                response["Accepted"] = request["Key"] in info["accepted"]
                response["ExitCode"] = info.get("ExitCode")
        if request["Op"] in ("send", "resize"):
            raise ValueError("terminal has exited")
    if request["Op"] == "close":
        shutil.rmtree(folder)
        return {}
    with open("output", "rb") as log:
        log.seek(request["Offset"])
        response["Output"] = base64.b64encode(log.read()).decode()
    return response


try:
    req = json.loads(sys.stdin.buffer.readline())
    if not re.fullmatch(r"term_[a-z0-9]+", req["ID"]):
        raise ValueError("invalid terminal ID")
    folder = os.path.expanduser("~/.cache/clara/terminals/" + req["ID"])
    print(json.dumps(exchange(req)))
except Exception as error:
    sys.exit(str(error))
