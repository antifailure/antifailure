"""Share short task updates between agents using the same checkout or worktrees."""

import argparse
import json
import sqlite3
import subprocess
from pathlib import Path


def database():
    common = subprocess.check_output(
        ['git', 'rev-parse', '--path-format=absolute', '--git-common-dir'], text=True)
    return Path(common.strip()) / 'tasks.sqlite'


def check_text(name, value):
    if not isinstance(value, str) or not value.strip() or not value.isprintable() or len(value) > 240:
        raise ValueError(f'{name} must be one nonblank line of at most 240 characters')
    if value != value.strip():
        raise ValueError(f'remove extra spaces around {name}')


def find(db, key):
    row = db.execute('SELECT * FROM tasks WHERE id = ?', (key,)).fetchone()
    return dict(row) if row else None


def save(db, task):
    for field in ('id', 'title'):
        check_text(field, task[field])
    if task['status'] not in ('open', 'working', 'blocked', 'done'):
        raise ValueError('unknown task status')
    if task['status'] == 'open':
        if task['owner'] != '':
            raise ValueError('open tasks cannot have an owner')
    else:
        check_text('owner', task['owner'])
    if task['note'] != '' or task['status'] in ('blocked', 'done'):
        check_text('note', task['note'])
    # Writers hold BEGIN IMMEDIATE. Each change gets a unique number so readers
    # can ask for just the tasks that changed since their last visit.
    db.execute('''INSERT OR REPLACE INTO tasks
                  SELECT :id, :title, :status, :owner, :note, coalesce(max(rev), 0) + 1
                  FROM tasks''', task)


def change(db, args):
    task = find(db, args.id)
    if args.command == 'add':
        if task:
            raise ValueError(f'{args.id} already exists')
        task = dict(id=args.id, title=args.title, status='open', owner='', note='')
    elif not task:
        raise ValueError(f'no task named {args.id}')
    elif args.command == 'claim':
        if task['status'] != 'open':
            raise ValueError(f"{args.id} is {task['status']} ({task['owner']})")
        task.update(owner=args.owner, status='working')
    else:
        if task['status'] not in ('working', 'blocked') or task['owner'] != args.owner:
            raise ValueError('only the current owner can update an active task')
        task.update(status=args.status, note=args.note)
        if args.status == 'open':
            task['owner'] = ''
    save(db, task)
    return find(db, args.id)


def sync(db, entries):
    if not isinstance(entries, list):
        raise ValueError('expected a JSON list of tasks')
    changed = []
    seen = set()
    for entry in entries:
        if not isinstance(entry, dict) or 'id' not in entry:
            raise ValueError('each task needs an id')
        check_text('id', entry['id'])
        key = entry['id']
        if key in seen:
            raise ValueError(f'duplicate task: {key}')
        seen.add(key)
        current = find(db, key)
        if not current and 'title' not in entry:
            raise ValueError(f'a new task needs a title: {key}')
        # An entry may leave out what stays as it was.
        task = dict(title='', status='open', owner='', note='', rev=0)
        task.update(entry)
        if task.keys() != {'id', 'title', 'status', 'owner', 'note', 'rev'}:
            raise ValueError(f'unexpected fields for {key}')
        rev = task.pop('rev')
        if type(rev) is not int or rev < 0:
            raise ValueError('rev must be a nonnegative integer')
        if current:
            expected = current.pop('rev')
            task = {k: entry.get(k, v) for k, v in current.items()}
            if task == current:
                continue
            if rev != expected:
                raise ValueError(f'{key} changed. Read the latest list before syncing.')
            if current['status'] == 'done' or (
                    current['owner'] and task['owner'] not in ('', current['owner'])):
                raise ValueError(f'cannot replace a completed task or another owner: {key}')
        save(db, task)
        changed.append(find(db, key))
    return changed


def run(db, args):
    db.row_factory = sqlite3.Row
    db.execute('''CREATE TABLE IF NOT EXISTS tasks (
        id TEXT PRIMARY KEY, title TEXT, status TEXT, owner TEXT, note TEXT, rev INTEGER UNIQUE
    )''')
    if args.command == 'list':
        rows = db.execute('SELECT * FROM tasks WHERE rev > ? ORDER BY rev', (args.since,))
        return [dict(row) for row in rows]
    if args.command == 'sync':
        entries = json.loads(args.file.read_text(encoding='utf-8'))
    db.execute('BEGIN IMMEDIATE')
    if args.command == 'sync':
        return sync(db, entries)
    return change(db, args)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--db', type=Path, help='use a shared local database instead of this clone')
    commands = parser.add_subparsers(dest='command', required=True)
    commands.add_parser('list').add_argument('--since', type=int, default=0)
    commands.add_parser('sync').add_argument('file', type=Path)
    add = commands.add_parser('add')
    add.add_argument('id')
    add.add_argument('title')
    claim = commands.add_parser('claim')
    update = commands.add_parser('update')
    for command in (claim, update):
        command.add_argument('id')
        command.add_argument('owner')
    update.add_argument('status', choices=('working', 'blocked', 'done', 'open'))
    update.add_argument('note')
    args = parser.parse_args()
    try:
        with sqlite3.connect(args.db or database()) as db:
            result = run(db, args)
        print(json.dumps(result, separators=(',', ':')))
    except (OSError, ValueError, sqlite3.Error, subprocess.CalledProcessError) as error:
        parser.exit(1, f'tasks: {error}\n')


if __name__ == '__main__':
    main()
