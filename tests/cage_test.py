#!/usr/bin/env python3
"""Exercise the executable in a private Cage. Never execute a session command."""

import json
import os
from pathlib import Path
import select
import socket
import stat
import struct
import subprocess as sp
import sys
import tempfile
import time


def listener(path):
    server = socket.socket(socket.AF_UNIX)
    server.bind(str(path))
    server.listen()
    server.settimeout(8)
    return server


def frame(connection):
    def exact(size):
        data = connection.recv(size, socket.MSG_WAITALL)
        assert len(data) == size, "unexpected greeter EOF"
        return data

    size, = struct.unpack("=I", exact(4))
    assert 0 < size <= 10240
    return json.loads(exact(size))


def send(connection, value):
    body = json.dumps(value).encode()
    data = struct.pack("=I", len(body)) + body
    for part in (data[:2], data[2:7], data[7:]):
        connection.sendall(part)


def snapshot():
    result = {}
    for path in Path("state").iterdir():
        info = path.lstat()
        assert stat.S_ISREG(info.st_mode) and info.st_nlink == 1
        assert stat.S_IMODE(info.st_mode) == 0o600 and info.st_uid == os.geteuid()
        result[path.name] = (info.st_ino, info.st_mtime_ns, path.read_text())
    return result


def conversation(app, keyboard, conn, mode, before):
    def press(code):
        keyboard.stdin.write(f"{code}\n")
        keyboard.stdin.flush()
        assert keyboard.stdout.readline().strip() == "sent"

    conn.settimeout(5)
    # No automatic authentication from restored preferences. Give the first
    # layout and queued focus change time to finish. Never retry a submission.
    assert not select.select([conn], [], [], 2.0)[0]
    if mode == "shutdown":
        for code in (50, 30, 49, 22, 30, 38):  # synthetic username: manual
            press(code)
            time.sleep(0.04)
    press(28)
    user = "manual" if mode == "shutdown" else "sample"
    assert frame(conn) == {"type": "create_session", "username": user}
    kinds = ("secret", "visible", "info", "error") if mode == "ack" else ("secret",)
    for kind in kinds:
        send(conn, {"type": "auth_message", "auth_message_type": kind,
                    "auth_message": f"Synthetic {kind} <b>plain text</b>"})
        assert not select.select([conn], [], [], 0.35)[0]
        if mode == "shutdown":
            app.terminate()
            assert frame(conn) == {"type": "cancel_session"}
            assert not select.select([conn], [], [], 0.1)[0]
            assert app.poll() is None
            send(conn, {"type": "success"})
            return
        press(28)
        answer = "" if kind in ("visible", "secret") else None
        assert frame(conn) == {"type": "post_auth_message_response", "response": answer}
    send(conn, {"type": "success"})
    assert frame(conn) == {"type": "start_session", "cmd": ["'/usr/bin/weston'"],
                           "env": ["XDG_SESSION_TYPE=wayland", "XDG_SESSION_DESKTOP=weston"]}
    assert snapshot() == before and app.poll() is None
    if mode == "lost-ack":
        conn.shutdown(socket.SHUT_RDWR)
        time.sleep(0.3)
        assert app.poll() is None, "expected a terminal warning"
        app.terminate()
    else:
        send(conn, {"type": "success"})


def inside(mode):
    root = Path.cwd()
    assert root.name.startswith("waylight-test-")
    assert os.environ["XDG_RUNTIME_DIR"] == os.environ["WAYLIGHT_TEST_RUNTIME"] == str(root / "runtime")
    assert os.environ["WLR_BACKENDS"] == "headless" and os.environ["WLR_LIBINPUT_NO_DEVICES"] == "1"
    display = os.environ["WAYLAND_DISPLAY"]
    assert display.startswith("wayland-") and "/" not in display
    assert os.environ["GREETD_SOCK"] == str(root / "greetd.sock")
    for bus in ("SYSTEM", "SESSION"):
        assert os.environ[f"DBUS_{bus}_BUS_ADDRESS"] == f"unix:path={root}/{bus}.sock"
    state = root / "state"
    state.mkdir(mode=0o700)
    if mode not in ("preview", "browser"):
        for name, value in (("session", "weston.desktop"), ("username", "sample")):
            if mode != "shutdown" or name != "username":
                (state / name).write_text(value)
                (state / name).chmod(0o600)
    before = snapshot()
    with listener("greetd.sock") as server:
        if mode in ("preview", "browser"):
            with listener("SYSTEM.sock") as system:
                app = sp.Popen(["./waylight-weld", "--" + mode])
                try:
                    assert not select.select([server, system], [], [], 3.0)[0]
                    assert app.poll() is None
                finally:
                    app.terminate()
                    app.wait(timeout=5)
        else:
            # Missing private bus sockets exercise password fallback without zdr.
            with sp.Popen(["./keyboard"], stdin=sp.PIPE, stdout=sp.PIPE, text=True) as keys:
                assert keys.stdout.readline().strip() == "ready"
                time.sleep(0.4)
                app = sp.Popen(["./waylight-weld", "--real", "--state-dir", state])
                try:
                    conn, _ = server.accept()
                    with conn:
                        conversation(app, keys, conn, mode, before)
                    assert app.wait(timeout=6) == (0 if mode == "ack" else 1)
                    assert not select.select([server], [], [], 0)[0], "unexpected reconnect"
                finally:
                    if app.poll() is None:
                        app.kill()
                        app.wait()
    after = snapshot()
    if mode == "ack":
        assert {k: v[2] for k, v in after.items()} == {"username": "sample", "session": "weston.desktop"}
        assert all(after[k][0] != before[k][0] for k in before), "expected atomic replacement"
    else:
        assert after == before, "preferences changed without acknowledged handoff"
    Path("passed").touch()


def main():
    project = Path(__file__).resolve().parent
    with tempfile.TemporaryDirectory(prefix="waylight-test-") as temporary:
        root = Path(temporary)
        sp.run(["go", "build", "-mod=readonly", "-o", root / "waylight-weld", "."], cwd=project, check=True)
        flags = sp.check_output(["pkg-config", "--cflags", "--libs", "wayland-client", "xkbcommon"], text=True).split()
        sp.run(["cc", "-Wall", "-Wextra", "-Werror", project.parent / "tests/keyboard.c", "-o", root / "keyboard", *flags], check=True)
        for mode in ("preview", "browser", "ack", "shutdown", "lost-ack"):
            with tempfile.TemporaryDirectory(prefix="waylight-test-") as work:
                case = Path(work)
                for name in ("waylight-weld", "keyboard"):
                    (case / name).symlink_to(root / name)
                runtime = case / "runtime"
                runtime.mkdir(mode=0o700)
                env = dict(PATH=os.environ["PATH"], HOME=work, XDG_RUNTIME_DIR=str(runtime),
                           WAYLIGHT_TEST_RUNTIME=str(runtime), WLR_BACKENDS="headless",
                           WLR_LIBINPUT_NO_DEVICES="1", WLR_RENDERER="pixman",
                           SDL_VIDEO_DRIVER="wayland", GREETD_SOCK=str(case / "greetd.sock"),
                           DBUS_SESSION_BUS_ADDRESS=f"unix:path={case}/SESSION.sock",
                           DBUS_SYSTEM_BUS_ADDRESS=f"unix:path={case}/SYSTEM.sock")
                result = sp.run(["cage", "-d", "--", sys.executable, Path(__file__).resolve(), "--inside", mode],
                                cwd=case, env=env, capture_output=True, text=True, timeout=30)
                assert result.returncode == 0 and (case / "passed").exists(), result.stdout + result.stderr
                print(f"PASS private Cage: {mode}", flush=True)


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("Run with assertions enabled.")
    if len(sys.argv) == 3 and sys.argv[1] == "--inside":
        inside(sys.argv[2])
    else:
        main()
