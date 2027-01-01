"""Expose stream names, raw terminal bytes and exit codes lost in rendered text."""
import fcntl
import json
import os
from pathlib import Path
import pty
import select
import signal
import struct
import subprocess
import sys
import termios
import time

parcels = ['/node', '--import', '/examples/replies.mjs', '/examples/parcels.mjs']
board = ['/node', '/examples/board.mjs']
seating = ['/usr/bin/python3', '/examples/seating.py']


def report(result):
    print('status:', result.returncode)
    print('stdout:', result.stdout)
    print('stderr:', result.stderr)


def parcel(seed, args):
    store = Path('/work/.parcels')
    if seed == 'blocked':
        store.touch()
    elif seed not in ('empty', 'readback', 'interrupt'):
        store.mkdir()
        rows = [dict(id=i, text=f'Box {i}', done=False) for i in range(1, 11)]
        if seed == 'long':
            rows[0]['text'] = 'Box 1 ' + 'a' * 80 + ' END'
        (store / 'parcels.json').write_text('{' if seed == 'damaged' else json.dumps(rows))
    if seed == 'long':
        terminal('colour', parcels + args)
    elif seed == 'interrupt':
        with subprocess.Popen(parcels + args, stderr=subprocess.PIPE) as child:
            assert child.stderr.readline().strip() == b'Waiting for reply'
            child.send_signal(signal.SIGINT)
            wait(child)
    else:
        def run(argv):
            try:
                report(subprocess.run(parcels + argv, capture_output=True, text=True, timeout=8))
            except subprocess.TimeoutExpired:
                print('still running')
        run(args)
        if seed == 'readback':
            run(['list'])


def wait(child):
    try:
        print('exit:', child.wait(timeout=2))
    except subprocess.TimeoutExpired:
        child.kill()
        print('still running')


def show(data):
    print(data.decode().replace('\x1b', '\\x1b'))


def resize(fd, cols):
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack('HHHH', 12, cols, 0, 0))


def terminal(action, argv):
    master, slave = pty.openpty()
    resize(slave, 80)
    with subprocess.Popen(argv, stdin=slave, stdout=slave, stderr=slave) as child:
        def until(token):
            data = bytearray()
            end = time.monotonic() + 3
            while token not in data:
                if not select.select([master], [], [], max(0, end - time.monotonic()))[0]:
                    break
                data.extend(os.read(master, 4096))
            show(data)
            return token in data

        if argv == board:
            assert until(b'q quit')
            if action == 'resize':
                resize(master, 20)
                child.send_signal(signal.SIGWINCH)
                if until(b'Too small'):
                    print('Resize: Too small')
            os.write(master, b'\x03' if action == 'interrupt' else b'q')
        elif argv == seating:
            assert until(b'Your name')
            if action == 'interrupt':
                child.send_signal(signal.SIGINT)
            else:
                os.write(master, b'Guest\n2\n2026-03-14\n')
                assert until(b'Password: ')
                os.write(master, b'AF_FAKE_SEATING_CODE\n')
                assert until(b'[y/N]: ')
                os.write(master, b'n\n')
        wait(child)
        while select.select([master], [], [], 0)[0]:
            show(os.read(master, 4096))
    os.close(slave)
    os.close(master)


if __name__ == '__main__':
    app, action, *args = sys.argv[1:]
    if app == 'parcels':
        parcel(action, args)
    elif app == 'board':
        terminal(action, board)
    elif app == 'seating':
        terminal(action, seating)
    print('Observation complete')
