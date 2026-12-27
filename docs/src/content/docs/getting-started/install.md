---
title: Install options
description: Install Antifailure on macOS, Linux, Windows or WSL, choose a folder or a build, and update it.
sidebar:
  order: 4
---

The [quickstart](/docs/getting-started/quickstart) has the short version. This
page covers everything else.

## macOS, Linux and WSL

```bash
curl -fsSL https://antifailure.dev/install.sh | sh
```

The installer downloads the newest build, checks its checksum and puts `af` in
`~/.antifailure/bin`. You can read
[the script](https://github.com/antifailure/antifailure/blob/main/install.sh)
first.

In WSL 2, run this command inside WSL. In Git Bash, MSYS2 or Cygwin, use the
Windows installer.

### Your PATH

The installer adds one line to your shell's startup file so new terminals find
`af`, and tells you which file it changed. Delete that line to undo it. For the
terminal you already have open, run:

```bash
export PATH="$HOME/.antifailure/bin:$PATH" && af start
```

To leave your startup file alone:

```bash
curl -fsSL https://antifailure.dev/install.sh | AF_NO_MODIFY_PATH=1 sh
```

In GitHub Actions the installer writes to `GITHUB_PATH`, so later steps find
`af`.

## Windows

Run this in PowerShell:

```powershell
irm https://antifailure.dev/install.ps1 | iex
```

It installs `af.exe` in `%USERPROFILE%\.antifailure\bin` and adds that folder to
your user PATH. It works on x64 and Arm. Docker Desktop must use Linux
containers, which is its default.

`af.exe` is not code signed yet:

* If you downloaded the zip in a browser, Windows may block it. Run
  `Unblock-File` on the zip before you extract it.
* If Smart App Control is on, Windows may refuse to run it. Install from WSL.

## Settings

Set these as environment variables when you run either installer.

| Variable | What it does |
| --- | --- |
| `AF_VERSION` | Installs one build, such as `20261212-153045-1a2b3c4`. |
| `AF_PREFIX` | Installs everything in another folder. |
| `AF_BIN_DIR` | Puts only `af` in another folder. |
| `AF_NO_MODIFY_PATH` | Set to `1` to leave your PATH alone. |

For example, on macOS or Linux:

```bash
curl -fsSL https://antifailure.dev/install.sh | AF_PREFIX=/opt/antifailure sh
```

On Windows:

```powershell
$env:AF_VERSION = '<build id>'; irm https://antifailure.dev/install.ps1 | iex
```

You need permission to write to the folder without `sudo`. Build ids are on the
[releases page](https://github.com/antifailure/antifailure/releases).

## Update

```bash
af update
```

This installs the newest build after checking its checksum. If you installed the
test browser's runner, it installs the new runner too, and ends with an error if
that fails. To look without changing anything, run `af update --check`.

If you update with the install command, run `af runner install` after it. Until you
do, the browser checks of the old version run, and the report says so.

If a package manager installed `af`, update it there. The enterprise edition has
its own download, and `af update` does not replace it.
