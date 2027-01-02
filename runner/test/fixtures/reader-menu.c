// A standalone book reader with no files or network access.
#include <stdio.h>
#include <stdlib.h>
#include <termios.h>
#include <unistd.h>

int main(void) {
    struct termios mode;
    if (tcgetattr(STDIN_FILENO, &mode) != 0) return 1;
    mode.c_lflag &= ~(ICANON | ECHO);
    if (tcsetattr(STDIN_FILENO, TCSANOW, &mode) != 0) return 1;
    if (getenv("HOME") || access("/etc/passwd", F_OK) == 0) return 1;
    puts("Reader\n7. Contents\n3. Next page");
    switch (getchar()) {
        case '7': puts("Chapter list"); return 0;
        case '3': puts("Page two"); return 0;
        default: return 1;
    }
}
