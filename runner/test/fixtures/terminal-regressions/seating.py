"""A program that asks questions, one line at a time. Healthy as it stands."""
import datetime
import getpass
import os
import signal
import sys

FAULTS = {os.getenv("TEST_FAULT")}


def bad(name):
    return name in FAULTS


def ask(question, fallback=None):
    shown = f"{question} [{fallback}]: " if fallback else f"{question}: "
    answer = input(shown).strip()
    return answer or (fallback if not bad("default_lost") else "") or ""


def ask_number(question, low, high):
    while True:
        answer = ask(question)
        if bad("number_trace"):
            return int(answer)
        if bad("number_unchecked"):
            return answer
        if answer.isascii() and answer.isdigit() and (low <= int(answer[:9]) <= high or bad("range_unchecked")):
            return int(answer)
        print(f"Please enter a number from {low} to {high}.")


def ask_yes(question):
    while True:
        answer = input(f"{question} [y/N]: ").strip()
        if bad("maybe_is_yes"):
            return answer not in ("n", "N", "no", "")
        if bad("enter_is_yes") and not answer:
            return True
        if bad("capital_is_no"):
            return answer == "y"
        low = answer.lower()
        if low in ("y", "yes"):
            return True
        if low in ("", "n", "no"):
            return False
        print("Please answer y or n.")


def main():
    if bad("deaf"):
        signal.signal(signal.SIGINT, signal.SIG_IGN)
    name = ask("Your name", "Guest")
    guests = ask_number("How many guests (1-12)", 1, 12)
    while True:
        day = ask("Day (YYYY-MM-DD)")
        try:
            datetime.date.fromisoformat(day)
            break
        except ValueError:
            if bad("date_unchecked") and day:
                break
            print("Please enter a day such as 2026-03-14.")
    if sys.stdin.isatty() and not bad("password_echo"):
        code = getpass.getpass("Password: ")
    else:
        code = input("Password: ")
    if bad("password_printed"):
        print(f"Using password {code}")
    window = ask_yes("A table by the window?")
    if bad("ansi_left") and sys.stdout.isatty():
        print("\033[31m", end="")
    print(f"Noted for {name}, {guests} {'guest' if guests == 1 else 'guests'}{', by the window' if window else ''}.")


def forever():
    # Bound the example even if the runner misses repeated prompts.
    for _ in range(32):
        try:
            return main()
        except EOFError:
            print("Try again")


if __name__ == "__main__":
    for stream in (sys.stdin, sys.stdout):
        stream.reconfigure(encoding="utf-8", errors="replace")
    try:
        if bad("eof_forever"):
            forever()
        else:
            main()
    except EOFError:
        if bad("eof_trace"):
            raise
        print("\nThe input ended before everything was answered.", file=sys.stderr)
        sys.exit(1)
    except KeyboardInterrupt:
        if bad("interrupt_trace"):
            raise
        print("\nStopped.", file=sys.stderr)
        sys.exit(130)
