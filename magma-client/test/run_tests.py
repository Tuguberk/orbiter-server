#!/usr/bin/env python3
"""Tests of orbiter-magma-client: python3 run_tests.py <client>

They use mock_server.py and fake_magma.py. They do not need Magma, and they
say nothing about how the client works with the real Magma.
"""

import glob
import os
import signal
import subprocess
import sys
import tempfile
import threading
import time
import traceback
from concurrent.futures import ThreadPoolExecutor

from mock_server import MockServer

HERE = os.path.dirname(os.path.abspath(__file__))
CLIENT = os.path.abspath(sys.argv[1])
FAKE_MAGMA = os.path.join(HERE, "fake_magma.py")
TOKEN = "secret-token-0123456789"


def sample(name):
    with open(os.path.join(HERE, "accepted", name), "rb") as f:
        return f.read()


# On Linux the search for leaks takes seconds at the end of every process. It
# is left out for the many short commands, not for the clients with a server.
STOP_LIMIT = 30 if CLIENT.endswith("-sanitized") else 5


def run(*args):
    return subprocess.run([CLIENT, *args], capture_output=True, text=True,
                          timeout=60,
                          env=dict(os.environ, ASAN_OPTIONS="detect_leaks=0"))


def write(path, text, mode):
    with open(path, "w") as f:
        f.write(text)
    os.chmod(path, mode)
    return path


def is_alive(pid):
    try:
        os.kill(pid, 0)
        if os.path.isdir("/proc/self"):  # Linux: a zombie is dead
            with open("/proc/%d/stat" % pid) as f:
                return f.read().rsplit(")", 1)[1].split()[0] != "Z"
        return True
    except (ProcessLookupError, FileNotFoundError):
        return False


def assert_dead(pids):
    """The child of Magma may need a moment to die after it was killed."""
    end = time.time() + 2
    while any(is_alive(p) for p in pids):
        assert time.time() < end, "still running"
        time.sleep(0.02)


class Client:
    """A running client with its own directory for temporary files."""

    started = []

    def __init__(self, server, magma=FAKE_MAGMA, hang=False, token=TOKEN,
                 token_mode=0o600):
        self.home = tempfile.TemporaryDirectory()
        self.tmp = os.path.join(self.home.name, "tmp")
        os.mkdir(self.tmp)
        self.pid_file = os.path.join(self.home.name, "pids")
        self.log = open(os.path.join(self.home.name, "log"), "w+")
        token_file = write(os.path.join(self.home.name, "token"), token + "\n",
                           token_mode)
        env = dict(os.environ, TMPDIR=self.tmp)
        if hang:
            env["FAKE_MAGMA_HANG"] = self.pid_file
        self.process = subprocess.Popen(
            [CLIENT, "--server", server.url, "--token-file", token_file,
             "--magma", magma], stderr=self.log, env=env)
        Client.started.append(self.process)

    def magma_pids(self):
        end = time.time() + 20
        while not os.path.exists(self.pid_file):
            assert time.time() < end, "Magma was not started"
            time.sleep(0.05)
        with open(self.pid_file) as f:
            pids = [int(x) for x in f.read().split()]
        assert len(pids) == 2 and all(is_alive(p) for p in pids)
        return pids

    def stop(self, signal_number=signal.SIGTERM):
        """Stops the client, checks that nothing is left, returns the log."""
        start = time.time()
        self.process.send_signal(signal_number)
        code = self.process.wait(STOP_LIMIT + 5)
        log = self.end()
        assert code == 0, "exit code %d\n%s" % (code, log)
        assert time.time() - start < STOP_LIMIT, "stopping took too long"
        assert log.rstrip().endswith("stopped"), log
        return log

    def end(self):
        self.log.seek(0)
        log = self.log.read()
        self.log.close()
        left = os.listdir(self.tmp)
        self.home.cleanup()
        assert left == [], "left behind: %s" % left
        assert TOKEN not in log, "the token is in the log"
        return log


# -- the check ---------------------------------------------------------------

def test_accepted_files():
    names = glob.glob(os.path.join(HERE, "accepted", "*.magma"))
    assert len(names) == 8  # seven templates, one of them twice
    for name in names:
        result = run("--check", name)
        assert result.returncode == 0, result.stdout


def test_refused_files():
    names = glob.glob(os.path.join(HERE, "refused", "*.magma"))
    assert len(names) > 30
    for name in names:
        result = run("--check", name)
        assert result.returncode == 1 and "refused" in result.stdout, \
            name + " " + result.stdout + result.stderr


def test_message_names_token_and_line():
    result = run("--check", os.path.join(HERE, "refused", "system.magma"))
    assert "line 3: 'System' is not allowed" in result.stdout, result.stdout


def test_large_programs():
    with tempfile.TemporaryDirectory() as d:
        tail = '\nSetOutputFile("a.txt");\nUnsetOutputFile();\n'
        for filler in ["(1, 2)\n", "(", "G", "1", '"%o"', "\n"]:
            size = 8 * 1024 * 1024 - len(tail)
            text = (filler * (size // len(filler) + 1))[:size // len(filler)
                                                        * len(filler)]
            start = time.time()
            result = run("--check", write(d + "/f", text + tail, 0o600))
            assert time.time() - start < 20, "slow for %r" % filler
            assert (result.returncode == 0) == (filler != "G"), result.stdout
        result = run("--check", write(d + "/f", " " * 2**23 + tail, 0o600))
        assert "larger than 8 MiB" in result.stdout, result.stdout


# -- the options -------------------------------------------------------------

def test_server_addresses():
    with tempfile.TemporaryDirectory() as d:
        token = write(d + "/token", TOKEN, 0o600)
        for server in ["http://example.org", "example.org", "ftp://localhost",
                       "http://localhost.example.org", "http://127.0.0.1.nip.io",
                       "http://127.0.0.1@example.org", "file:///etc/passwd",
                       "http://example.org#@localhost", ""]:
            result = run("--server", server, "--token-file", token)
            assert result.returncode == 2, server
            assert TOKEN not in result.stderr


def test_wrong_options():
    for args in [["--what"], ["--run"], [], ["--memory-mb", "0", "--run", "x"],
                 ["--server", "https://example.org", "--token-file", "/none"]]:
        assert run(*args).returncode == 2, args


# -- running Magma -----------------------------------------------------------

def read_classes(text, degree):
    """Reads like conjugacy_classes_and_normalizers::read_magma_output_file."""
    numbers = iter(int(x) for x in text.split())

    def permutation():
        p = tuple(next(numbers) for _ in range(degree))
        assert sorted(p) == list(range(1, degree + 1))
        return p

    classes = [(next(numbers), next(numbers), permutation())
               for _ in range(next(numbers))]
    normalizers = [(next(numbers), [permutation() for _ in range(next(numbers))])
                   for _ in classes]
    assert next(numbers, None) is None
    return classes, normalizers


def test_run_classes_of_sym_4():
    result = run("--run", HERE + "/accepted/Sym_4_classes.magma",
                 "--magma", FAKE_MAGMA)
    classes, normalizers = read_classes(result.stdout, 4)
    assert [c[:2] for c in classes] == [(1, 1), (2, 3), (2, 6), (3, 8), (4, 6)]
    assert [n[0] for n in normalizers] == [24, 8, 4, 6, 8]


def test_run_order_1440():
    start = time.time()
    result = run("--run", HERE + "/accepted/PGGL_2_9_classes.magma",
                 "--magma", FAKE_MAGMA)
    assert time.time() - start < 20
    classes, _ = read_classes(result.stdout, 10)
    assert len(classes) == 13  # the known number for Aut(A_6)
    assert sum(c[1] for c in classes) == 1440


def test_run_normalizer():
    result = run("--run", HERE + "/accepted/normalizer_of_2A_in_PGGL_2_4.magma",
                 "--magma", os.path.relpath(FAKE_MAGMA))
    numbers = result.stdout.split()
    # a transposition in Sym(5): the normalizer is Sym(2) x Sym(3)
    assert numbers[0] == "12", result.stdout + result.stderr
    assert len(numbers) == 2 + 5 * int(numbers[1])


def test_missing_magma():
    result = run("--run", HERE + "/accepted/Sym_4_classes.magma",
                 "--magma", "/none/magma")
    assert result.returncode == 1 and "cannot start" in result.stderr


# -- with a server -----------------------------------------------------------

def test_success_and_next_task():
    server = MockServer(TOKEN)
    client = Client(server)
    server.add_task(1, sample("Sym_4_classes.magma"))
    server.add_task(2, sample("normalizer_of_2A_in_PGGL_2_4.magma"))
    assert server.wait_for("result").startswith(b"5\n1 1 1 2 3 4 \n")
    assert server.wait_for("result", count=2).startswith(b"12\n")
    assert server.wait_for("poll", count=5) is not None
    assert "warning" not in client.stop(signal.SIGINT)
    server.stop()


def test_refused_program():
    server = MockServer(TOKEN)
    client = Client(server, token_mode=0o644)
    server.add_task(1, b'System("id");\n')
    server.add_task(2, b" " * (9 * 1024 * 1024))
    assert b"line 1: 'System' is not allowed" in server.wait_for("error")
    assert b"larger than 8 MiB" in server.wait_for("error", count=2)
    assert "warning: others can read the token" in client.stop()
    server.stop()


def test_magma_error():
    server = MockServer(TOKEN)
    client = Client(server)
    server.add_task(1, sample("PGGL_2_4_subgroup_lattice.magma"))
    message = server.wait_for("error")
    assert b"does not know the program" in message, message
    assert b'In file "<path>", line 1' in message, message
    assert len(message) <= 8192
    client.stop()
    server.stop()


def with_script(script):
    """The error or result when a shell script plays the part of Magma."""
    server = MockServer(TOKEN)
    with tempfile.TemporaryDirectory() as d:
        client = Client(server, magma=write(d + "/magma", script, 0o700))
        server.add_task(1, sample("Sym_4_classes.magma"))
        end = time.time() + 40
        while time.time() < end:
            for kind in ["error", "result"]:
                body = server.wait_for(kind, timeout=0.1)
                if body is not None:
                    log = client.stop()
                    server.stop()
                    return kind, body, log
        raise AssertionError("no answer")


BEGIN = "#!/bin/sh\necho 'orbiter-magma-client: begin'\n"
END = "echo 'orbiter-magma-client: end'\n"
OUTPUT = "Sym_4_classes_out.txt"


def test_unfinished_output_is_no_result():
    kind, body, _ = with_script(BEGIN + "echo 5 > %s\necho oops\n" % OUTPUT)
    assert kind == "error" and body.endswith(b"oops\n"), body


def test_no_output():
    kind, body, _ = with_script(BEGIN + END)
    assert kind == "error" and b"Magma wrote no result" in body, body


def test_details_before_the_program_stay_here():
    kind, body, log = with_script("#!/bin/sh\necho no licence on host abc\n")
    assert kind == "error" and b"could not be started" in body, body
    assert b"abc" not in body and "no licence on host abc" in log


def test_much_output():
    kind, body, _ = with_script(
        BEGIN + "yes 'see /home/anna/x' | head -c 5000000\necho\necho last\n")
    assert kind == "error" and len(body) <= 8192
    assert b"anna" not in body and body.endswith(b"last\n")


def test_long_message_with_paths():
    kind, body, _ = with_script(BEGIN + "yes '/ / / /' | head -n 9000\n")
    assert kind == "error" and 4000 < len(body) <= 8192, len(body)


def test_large_results():
    script = BEGIN + "head -c %d /dev/zero > " + OUTPUT + "\n" + END
    size = 32 * 1024 * 1024
    kind, body, _ = with_script(script % size)
    assert kind == "result" and len(body) == size
    kind, body, _ = with_script(script % (3 * size))
    assert kind == "error" and b"larger than 32 MiB" in body, body


def test_magma_environment():
    kind, body, _ = with_script(
        BEGIN + "(ls -ld .; ls; echo $*; cat; for i in 3 4 5 6 7 8 9; do"
        " (eval \"true <&$i\") 2>/dev/null && echo open $i; done)"
        " > ../out\nmv ../out %s\n" % OUTPUT + END)
    assert kind == "result"
    assert b"open" not in body, body  # no connection of the client
    assert b"drwx------" in body, body
    assert b"-b -n -S 1 -l 2097152000 task.magma" in body, body


def test_time_limit():
    server = MockServer(TOKEN)
    client = Client(server, hang=True)
    server.add_task(1, sample("Sym_4_classes.magma"), limit=2)
    pids = client.magma_pids()
    assert b"time limit of 2 seconds" in server.wait_for("error")
    assert_dead(pids)
    client.stop()
    server.stop()


def test_cancellation():
    server = MockServer(TOKEN)
    client = Client(server, hang=True)
    server.cancelled.add(1)
    server.add_task(1, sample("Sym_4_classes.magma"), limit=60)
    pids = client.magma_pids()
    assert server.wait_for("keep-alive") is not None
    polls = sum(e[0] == "poll" for e in server.events)
    assert server.wait_for("poll", count=polls + 1) is not None
    assert_dead(pids)
    assert "cancelled" in client.stop()
    assert not any(e[0] in ("error", "result") for e in server.events)
    server.stop()


def test_stop_while_magma_runs():
    server = MockServer(TOKEN)
    client = Client(server, hang=True)
    server.add_task(1, sample("Sym_4_classes.magma"))
    pids = client.magma_pids()
    client.stop()
    assert_dead(pids)
    server.stop()


def test_stop_while_polling():
    server = MockServer(TOKEN, hold=50)
    client = Client(server)
    assert server.wait_for("poll") is not None
    client.stop()
    server.stop()


def test_bad_token():
    server = MockServer("another token")
    client = Client(server)
    assert client.process.wait(20) == 2
    assert "does not accept the token" in client.end()
    server.stop()


def test_server_restart_in_mid_poll():
    server = MockServer(TOKEN, hold=50)
    client = Client(server)
    assert server.wait_for("poll") is not None
    server.stop()
    time.sleep(2)
    server = MockServer(TOKEN, port=server.port)
    server.add_task(7, sample("Sym_4_classes.magma"))
    assert server.wait_for("result") is not None
    assert "trying again" in client.stop()
    server.stop()


def test_server_away_while_magma_runs():
    # Magma finishes while the server is down; the result arrives later.
    server = MockServer(TOKEN)
    with tempfile.TemporaryDirectory() as d:
        script = BEGIN + "sleep 2\necho 5 > %s\n" % OUTPUT + END
        client = Client(server, magma=write(d + "/magma", script, 0o700))
        server.add_task(1, sample("Sym_4_classes.magma"))
        assert server.wait_for("poll") is not None
        time.sleep(1)
        server.stop()
        time.sleep(3)
        server = MockServer(TOKEN, port=server.port)
        assert server.wait_for("result") == b"5\n"
        client.stop()
        server.stop()


def test_result_refused_once():
    server = MockServer(TOKEN)
    server.refuse_results = 1
    client = Client(server)
    server.add_task(1, sample("Sym_4_classes.magma"))
    result = server.wait_for("result")
    assert result and result == server.wait_for("refused result")
    client.stop()
    server.stop()


def main():
    tests = [(name, f) for name, f in globals().items()
             if name.startswith("test_")]
    failures = []
    lock = threading.Lock()

    def execute(test):
        name, f = test
        start = time.time()
        try:
            f()
            text = "ok    "
        except Exception:
            text = "FAILED"
            failures.append((name, traceback.format_exc()))
        with lock:
            print("%s %5.1f s  %s" % (text, time.time() - start, name[5:]),
                  flush=True)

    with ThreadPoolExecutor(8) as pool:
        list(pool.map(execute, tests))
    for process in Client.started:  # left over from a failed test
        if process.poll() is None:
            process.terminate()
    for name, text in failures:
        print("\n" + name + "\n" + text)
    print("%d tests, %d failed" % (len(tests), len(failures)))
    sys.exit(1 if failures else 0)


if __name__ == "__main__":
    main()
