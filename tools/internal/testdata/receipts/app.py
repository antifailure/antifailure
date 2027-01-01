"""Synthetic order and receipt. Only the native runner drives the browser."""
import json
import os
import subprocess
import sys
import threading
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

mode = Path("/app/mode").read_text().strip()


def sql(statement):
    return subprocess.check_output(
        ["psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-d", os.environ["DATABASE_URL"], "-c", statement],
        text=True,
    ).strip()


def commit():
    time.sleep(0.15)
    if mode != "missing":
        sql("insert into orders values(37, 'synthetic-target') on conflict do nothing; "
            "insert into pending select id from orders where id=37")
    if mode == "noworker":
        return
    subprocess.run([sys.executable, __file__, "worker"], check=True)


class Orders(BaseHTTPRequestHandler):
    def page(self, html):
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.end_headers()
        self.wfile.write(("<main>" + html + "</main>").encode())

    def do_GET(self):
        if self.path == "/order":
            self.page('<form method="post"><button>Submit order</button></form>')
        elif self.path == "/done":
            self.page("Order received")
        else:
            self.page("Ready")

    def do_POST(self):
        retry = self.path == "/retry"
        sql("insert into posts values (" + ("true" if retry else "false") + ")")
        if retry:
            commit()
            self.page("Order received")
            return
        backend = threading.Thread(target=commit)
        backend.start()
        backend.join(int(Path("/app/timeout-ms").read_text()) / 1000)
        if backend.is_alive():
            visible = sql("select count(*) from orders")
            self.send_error(504, "Gateway timeout")
            backend.join()
            Path("/tmp/at-timeout").write_text(visible)
            return
        self.send_response(303)
        self.send_header("Location", "/done")
        self.end_headers()


def inspect(path):
    # The HTTP server handles one request at a time. Wait for the
    # original backend to finish before reading the timeout observation.
    with urllib.request.urlopen("http://127.0.0.1:3000/ready", timeout=10) as response:
        assert response.status == 200
    history = [{"facts": ["ready"], "offers": ["inspect-write", "inspect-worker"]}]
    timed_out = Path("/tmp/at-timeout")
    if timed_out.exists():
        facts = ["timeout", "no-row" if timed_out.read_text() == "0" else "row-present"]
        if sql("select count(*) from orders") == "1":
            facts.append("committed")
        history = [{"facts": facts, "offers": ["retry"]}]
    for index, action in enumerate(path):
        if action == "retry":
            # Prior actions in this live copy have already run. Only
            # the newly selected action can submit another request.
            if index == len(path) - 1:
                request = urllib.request.Request("http://127.0.0.1:3000/retry", data=b"")
                with urllib.request.urlopen(request, timeout=5) as response:
                    assert response.status == 200
            history.append({"facts": ["accepted"], "offers": ["inspect-worker"]})
            continue
        worker = action == "inspect-worker"
        if worker and mode == "blind":
            history.append({"facts": ["unavailable"], "verdict": "blocked"})
            continue
        table = "receipts" if worker else "orders"
        count = int(sql("select count(*) from " + table))
        fact = "missing" if not count else "duplicate" if count > 1 else "single"
        state = {
            "posts": int(sql("select count(*) from posts")),
            "retries": int(sql("select count(*) from posts where retry")),
            "rows": int(sql("select count(*) from orders")),
        }
        if worker:
            state["job"] = count
        history.append({"facts": [fact], "state": state,
                        "verdict": "pass" if count == 1 else "fail"})
    print(json.dumps(history))


if __name__ == "__main__":
    if len(sys.argv) == 3 and sys.argv[1] == "deliver":
        slot = int(sys.argv[2])
        assert 1 <= slot <= 65535
        # Claim one item atomically. The engine decides whether to run
        # this consumer again by querying the copy after it exits.
        sql(f"""with claimed as (
            delete from pending where ctid = (
                select ctid from pending where id={slot} limit 1 for update skip locked
            ) returning id
        ) insert into notifications select id, recipient from claimed join orders using (id)""")
    elif len(sys.argv) == 1:
        sql("create table if not exists posts(retry boolean)")
        sql("create table if not exists orders(id integer primary key, recipient text); create table if not exists receipts(id integer)")
        sql("""create table if not exists pending(id integer);
            create table if not exists notifications(id integer, recipient text);
            create or replace view af_delivery_state as
              select id as slot,
                (select count(*) from pending where id=o.id) as pending,
                (select count(*) from notifications where id=o.id) as delivered
              from orders o where id=37""")
        HTTPServer(("0.0.0.0", 3000), Orders).serve_forever()
    elif sys.argv[1] == "worker":
        sql("insert into receipts select id from orders")
        if mode == "duplicate":
            sql("insert into receipts select id from orders")
    else:
        inspect(sys.argv[2:])
