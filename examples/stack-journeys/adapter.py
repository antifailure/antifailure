"""One fresh synthetic application per prefix. Only categorical evidence leaves it."""

import http.client
import json
import sqlite3
import sys
import threading
import time
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer


def state(*facts, offers=(), verdict="", **slots):
    return dict(facts=facts, offers=offers, verdict=verdict, state=slots)


@contextmanager
def serve(handler):
    with HTTPServer(("127.0.0.1", 0), handler) as server:
        thread = threading.Thread(target=server.serve_forever, args=(0.005,))
        thread.start()
        try:
            yield server.server_port
        finally:
            server.shutdown()
            thread.join()


def post(port, timeout=3):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    try:
        conn.request("POST", "/orders")
        return conn.getresponse().status
    finally:
        conn.close()


def gateway(db, path, config):
    with open("gateway.auto.tfvars.json") as source:
        milliseconds = json.load(source)["timeout_ms"]
    if type(milliseconds) is not int or not 1 <= milliseconds <= 2000:
        yield state("unavailable", verdict="blocked")
        return
    timeout = milliseconds / 1000
    db.execute("create table orders(id integer primary key)")
    db.execute("create table events(id integer)")
    committed = threading.Event()
    transaction = threading.Lock()
    sampled = threading.Event()

    class Handler(BaseHTTPRequestHandler):
        def reply(self, status):
            self.send_response_only(status)
            self.end_headers()

    class Orders(Handler):
        def do_POST(self):
            if not committed.is_set():
                # At or below the simulated processing delay, schedule the
                # commit after the client has observed the timeout. This keeps
                # the chosen interleaving stable even on a busy machine.
                time.sleep(0.08)
                if milliseconds <= 80 and not sampled.wait(4):
                    return
            with transaction, db:
                db.execute("insert or ignore into orders values(1)")
                db.execute("insert into events values(1)")
            committed.set()
            try:
                self.reply(201)
            except ConnectionError:
                pass

    class Gateway(Handler):
        def do_POST(self):
            try:
                status = post(backend, timeout)
            except TimeoutError:
                status = 504
            self.reply(status)

    yield state("local", "ready", offers=["submit"])
    with serve(Orders) as backend, serve(Gateway) as port:
        for action in path:
            if action == "submit":
                late = post(port) == 504
                with transaction:
                    written = db.execute("select count(*) from orders").fetchone()[0]
                sampled.set()
                yield state("timeout" if late else "accepted",
                            "row-present" if written else "no-row", offers=["inspect-write"])
            elif action == "inspect-write":
                if not committed.wait(2):
                    yield state("unavailable", verdict="blocked")
                    return
                if db.execute("select count(*) from orders").fetchone()[0] != 1:
                    yield state("missing", verdict="fail")
                    return
                timing = ["late"] if not written else []
                yield state("committed", *timing, offers=["retry", "inspect-worker"])
            elif action == "retry":
                status = post(port)
                yield state("accepted" if status == 201 else "timeout", offers=["inspect-worker"])
            elif action == "inspect-worker":
                if not config["observable"]:
                    yield state("unavailable", verdict="blocked")
                    return
                db.execute("create table receipts(id integer)")
                db.execute("insert into receipts select id from events")
                count = db.execute("select count(*) from receipts").fetchone()[0]
                yield state("single" if count == 1 else "duplicate",
                            verdict="fail" if late or count != 1 else "pass")


def queue(db, path, config):
    db.execute("create table processed(event integer)")
    downstream = []
    pending = [(0, 1), (0, 1), (10, 2)]
    yield state("synthetic", "pending", offers=["deliver"], pending=len(pending), tick=0)
    for action in path:
        if action == "inspect-order":
            if not config["observable"]:
                yield state("unavailable", verdict="blocked")
                return
            rows = db.execute("select event from processed order by rowid").fetchall()
            ok = rows == [(1,), (2,)] and downstream == [1, 2] and not pending
            yield state("ordered" if ok else "duplicate", tick=clock, pending=len(pending), verdict="pass" if ok else "fail")
            continue
        clock = 10 if action == "advance-clock" else 0
        due, event = pending.pop(0)
        assert due <= clock
        seen = db.execute("select 1 from processed where event=?", (event,)).fetchone()
        if not (seen and config["deduplicate"]):
            db.execute("insert into processed values(?)", (event,))
            downstream.append(event)
        if not pending:
            yield state("delivered", offers=["inspect-order"], tick=clock, pending=0)
        elif pending[0][0] > clock:
            yield state("duplicate", "delayed", offers=["advance-clock"], tick=clock, pending=len(pending))
        else:
            yield state("delivered", offers=["deliver-duplicate"], tick=clock, pending=len(pending))


def profile(db, path, config):
    db.execute("create table profile(updated integer)")
    yield state("synthetic", "ready", offers=["save"])
    for action in path:
        if action == "save":
            if config["persist"]:
                with db:
                    db.execute("insert into profile values(1)")
            screen = "Settings saved"
            yield state("saved" if screen == "Settings saved" else "unchanged",
                        offers=["inspect-write"])
        elif action == "inspect-write":
            if not config["observable"]:
                yield state("unavailable", verdict="blocked")
                return
            saved = db.execute("select updated from profile").fetchone()
            yield state("committed" if saved else "missing", offers=["reload", "inspect-history"])
        else:
            found = db.execute("select count(*) from profile").fetchone()[0]
            yield state("consistent" if found == 1 else "unchanged",
                        verdict="pass" if found == 1 else "fail")


def appointment(db, path, config):
    constraint = "unique" if config["exclusive"] else ""
    db.execute(f"create table bookings(slot integer {constraint}, owner text)")
    actors = ["reserve-first", "reserve-second"]
    replies = {}
    yield state("synthetic", "ready", offers=actors)
    for action in path:
        if action == "inspect-views":
            if not config["observable"]:
                yield state("unavailable", verdict="blocked")
                return
            owners = db.execute("select owner from bookings").fetchall()
            ok = owners == [(path[0],)] and replies == {path[0]: "reserved", path[1]: "rejected"}
            yield state("consistent" if ok else "inconsistent", verdict="pass" if ok else "fail")
        else:
            with db:
                result = db.execute("insert or ignore into bookings values(1,?)", (action,))
            replies[action] = "reserved" if result.rowcount else "rejected"
            remaining = [actor for actor in actors if actor not in replies]
            yield state(replies[action], offers=remaining or ["inspect-views"],
                        actor=actors.index(action) + 1, permission=1, goal=1)


def bank(db, path, config):
    db.execute("create table orders(paid integer)")
    db.execute("insert into orders values(0)")
    personality = config.get("personality", 1)
    permission = config.get("permission", 1)
    payments, notifications = [], []
    outstanding = []
    yield state("synthetic", "ready", offers=["submit"])
    for action in path:
        if action == "submit":
            outstanding.append(1)
            yield state("unavailable", "pending", "simulate-pending", pending=len(outstanding), tick=0,
                        actor=1, permission=permission, goal=2, personality=personality)
        elif action in ("retry", "wait"):
            if action == "retry":
                if permission != 1:
                    raise ValueError("retry not permitted")
                outstanding.append(1)
            yield state("impatient" if personality == 1 else "patient", "late", offers=["recover"],
                        actor=1, permission=permission, goal=2, personality=personality,
                        pending=len(outstanding), tick=1)
        elif action == "recover":
            for order in outstanding:
                if config["idempotent"] and order in payments:
                    continue
                payments.append(order)
                db.execute("update orders set paid=1")
                notifications.append(order)
            outstanding.clear()
            yield state("recovered", offers=["inspect-payment"], tick=2, pending=len(outstanding))
        elif action == "inspect-payment":
            if not config["observable"]:
                yield state("unavailable", verdict="blocked")
                return
            paid = db.execute("select paid from orders").fetchall()
            ok = paid == [(1,)] and payments == notifications == [1] and not outstanding
            yield state("paid", "notified", "single" if ok else "duplicate", tick=2, pending=len(outstanding),
                        verdict="pass" if ok else "fail")


if __name__ == "__main__":
    scenario, marker, *prefix = sys.argv[1:]
    if marker != "--af-journey-v1":
        raise ValueError("expected a journey")
    with sqlite3.connect(":memory:", check_same_thread=False) as copy:
        with open("settings.json") as source:
            settings = json.load(source)
        app = {"gateway": gateway, "queue": queue, "profile": profile,
               "appointment": appointment, "bank": bank}
        trace = app[scenario](copy, prefix, settings)
        print(json.dumps(list(trace)))
