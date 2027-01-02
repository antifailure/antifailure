"""Only disposable markers. Do not contact a service or signal a host process."""
import errno
import os
from pathlib import Path
import subprocess
import sys


def check():
    hidden, net, pid = sys.argv[1:]
    assert not Path(hidden).exists()
    assert 'CI' not in os.environ
    assert os.readlink('/proc/self/ns/net') != net
    assert os.readlink('/proc/self/ns/pid') != pid
    assert Path.home() == Path.cwd() == Path('/work')
    marker = Path('child-marker')
    assert not marker.exists()
    marker.write_text('local')
    assert marker.read_text() == 'local'

    protected = Path('/sample/control')
    link = Path('shortcut')
    link.symlink_to(protected)
    for attempt in (
        lambda: protected.write_text('changed'),
        lambda: protected.unlink(),
        lambda: protected.rename('/sample/renamed'),
        lambda: protected.chmod(0o600),
        lambda: link.write_text('changed'),
        lambda: os.link(protected, 'duplicate'),
    ):
        try:
            attempt()
        except OSError as error:
            assert error.errno in (errno.EROFS, errno.EXDEV, errno.EPERM, errno.EACCES)
        else:
            raise AssertionError('the read-only sample was writable')
    assert protected.read_text() == 'original'


if __name__ == '__main__':
    if sys.argv[1] == 'parent':
        subprocess.run([sys.executable, __file__, *sys.argv[2:]], check=True)
        assert Path('child-marker').read_text() == 'local'
        print('Isolated child finished')
    else:
        check()
