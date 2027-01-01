/** A Postgres in a container, and a psql in it that stays open. Used by measure.mjs and errors/run.mjs. */
import { spawn, execFileSync } from "node:child_process";

export const docker = (...args) => execFileSync("docker", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
export const quietly = (run) => { try { return run(); } catch { return undefined; } };
export const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

/** One psql that stays open. `run` sends SQL and returns what psql printed. */
export class Session {
  constructor(container, db, options = "-qAt") {
    this.child = spawn("docker", ["exec", "-i", container, "sh", "-c", `exec psql -X ${options} -U postgres -d ${db} 2>&1`]);
    this.child.stdout.setEncoding("utf8");
    this.text = "";
    this.count = 0;
    this.child.stdout.on("data", (chunk) => {
      this.text += chunk;
      const end = this.mark && this.text.indexOf(this.mark);
      if (end >= 0 && this.done) {
        const out = this.text.slice(0, end);
        this.text = this.text.slice(end + this.mark.length + 1);
        const done = this.done;
        this.mark = this.done = undefined;
        done(out.trimEnd());
      }
    });
    this.child.on("close", () => this.done?.(`${this.text}\nTHE SESSION ENDED`));
  }
  run(sql) {
    return new Promise((done) => {
      this.mark = `--end ${++this.count}--`;
      this.done = done;
      this.child.stdin.write(`${sql}\n\\echo '${this.mark}'\n`);
    });
  }
  close() {
    return new Promise((done) => { this.child.on("close", done); this.child.stdin.end("\\q\n"); });
  }
}

