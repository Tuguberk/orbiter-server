#!/usr/bin/env python3
"""A small server that speaks the remote Magma protocol, version 1, for tests.

By hand:  python3 mock_server.py <port> <token> <file.magma> ...
offers the files one after the other and prints what the client sends back.
"""

import re
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class HttpServer(ThreadingHTTPServer):
    daemon_threads = True

    def handle_error(self, request, client_address):
        if not isinstance(sys.exc_info()[1], ConnectionError):
            super().handle_error(request, client_address)


class MockServer:
    def __init__(self, token, port=0, hold=1.0):
        self.token = token
        self.hold = hold          # how long a poll waits for work
        self.tasks = []           # (id, time limit, code), not yet handed out
        self.cancelled = set()    # ids that are answered with 410
        self.refuse_results = 0   # so many results are answered with 503
        self.events = []          # (kind, id, body), in order of arrival
        self.changed = threading.Condition()
        self.running = True
        handler = type("Handler", (Handler,), {"mock": self})
        self.http = HttpServer(("127.0.0.1", port), handler)
        self.port = self.http.server_address[1]
        self.url = "http://127.0.0.1:%d" % self.port
        threading.Thread(target=self.http.serve_forever, args=(0.05,),
                         daemon=True).start()

    def stop(self):
        """Stops at once. Polls that wait are cut off without an answer."""
        with self.changed:
            self.running = False
            self.changed.notify_all()
        self.http.shutdown()
        self.http.server_close()

    def add_task(self, task, code, limit=60):
        with self.changed:
            self.tasks.append((task, limit, code))
            self.changed.notify_all()

    def record(self, kind, task=None, body=b""):
        with self.changed:
            self.events.append((kind, task, body))
            self.changed.notify_all()

    def wait_for(self, kind, timeout=30, count=1):
        """The body of the count-th event of this kind, None if too late."""
        end = time.time() + timeout
        with self.changed:
            while True:
                found = [e for e in self.events if e[0] == kind]
                if len(found) >= count:
                    return found[count - 1][2]
                if not self.changed.wait(max(0, end - time.time())):
                    return None


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    mock = None

    def log_message(self, *args):
        pass

    def answer(self, status, body=b"", headers=()):
        self.send_response(status)
        for name, value in headers:
            self.send_header(name, str(value))
        if status != 204:
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def is_authorized(self):
        if not self.mock.running:  # a connection from before the stop
            self.close_connection = True
            return False
        if self.headers.get("Authorization") == "Bearer " + self.mock.token:
            return True
        self.mock.record("unauthorized")
        self.answer(401)
        return False

    def do_GET(self):
        if not self.is_authorized():
            return
        mock = self.mock
        if self.path == "/magma/v1/task":
            mock.record("poll")
            with mock.changed:
                mock.changed.wait_for(lambda: mock.tasks or not mock.running,
                                      mock.hold)
                task = mock.tasks.pop(0) if mock.running and mock.tasks else None
            if not mock.running:
                self.close_connection = True
            elif task:
                self.answer(200, task[2], [("X-Task-Id", task[0]),
                                           ("X-Time-Limit", task[1])])
            else:
                self.answer(204)
            return
        match = re.fullmatch(r"/magma/v1/task/(\d+)", self.path)
        if not match:
            return self.answer(404)
        task = int(match.group(1))
        mock.record("keep-alive", task)
        self.answer(410 if task in mock.cancelled else 200)

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        if not self.is_authorized():
            return
        mock = self.mock
        match = re.fullmatch(r"/magma/v1/task/(\d+)/(result|error)", self.path)
        if not match:
            return self.answer(404)
        task, kind = int(match.group(1)), match.group(2)
        if kind == "result" and mock.refuse_results > 0:
            mock.refuse_results -= 1
            mock.record("refused result", task, body)
            return self.answer(503)
        mock.record(kind, task, body)
        self.answer(410 if task in mock.cancelled else 200)


def main():
    port, token, files = int(sys.argv[1]), sys.argv[2], sys.argv[3:]
    server = MockServer(token, port, hold=50)
    print("listening on", server.url, flush=True)
    for i, name in enumerate(files, 1):
        with open(name, "rb") as f:
            server.add_task(i, f.read())
    shown = 0
    while True:
        with server.changed:
            server.changed.wait_for(lambda: len(server.events) > shown, 1)
            new = server.events[shown:]
        shown += len(new)
        for kind, task, body in new:
            print("--", kind, task or "", flush=True)
            print(body.decode("ascii", "replace"), end="", flush=True)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
