#!/usr/bin/env python3
"""Loopback-only synthetic readsb feed for manual UDB testing."""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

state = "outside"
events = []
next_event_id = 0
lock = threading.Lock()


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, value):
        body = json.dumps(value).encode() + b"\n"
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        with lock:
            current = state
            current_events = list(events)
        if self.path == "/state":
            self.reply(200, {"state": current})
        elif self.path == "/events":
            self.reply(200, current_events)
        elif self.path == "/data/receiver.json":
            self.reply(200, {"lat": 0, "lon": 0})
        elif self.path == "/data/aircraft.json":
            if current == "outage":
                self.reply(503, {"error": "synthetic outage"})
                return
            aircraft = {"hex": "abc123", "flight": "TEST123", "lat": 0,
                        "lon": 0.1 if current == "outside" else 0.01,
                        "alt_baro": 5000, "gs": 200, "track": 270,
                        "seen": 0, "seen_pos": 0}
            self.reply(200, {"now": time.time(), "messages": 1, "aircraft": [aircraft]})
        else:
            self.reply(404, {"error": "unknown path"})

    def do_POST(self):
        global state, next_event_id
        if self.path not in ("/outside", "/inside", "/outage", "/goal", "/penalty"):
            self.reply(404, {"error": "unknown state"})
            return
        with lock:
            if self.path in ("/goal", "/penalty"):
                next_event_id += 1
                current = {"id": next_event_id, "kind": self.path[1:]}
                events.append(current)
                del events[:-100]
            else:
                state = self.path[1:]
                current = {"state": state}
        self.reply(200, current)


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", 18080), Handler).serve_forever()
