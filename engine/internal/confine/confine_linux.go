//go:build linux && (amd64 || arm64)

package confine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// minABI is the Landlock that also keeps signals inside. Without it a program
// could end other processes of the same person.
const minABI = 6

const (
	readFile = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE
	readAny  = readFile | unix.LANDLOCK_ACCESS_FS_READ_DIR
	// writeFile is what can be allowed on something that is not a directory.
	writeFile = readFile | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	writeAny  = writeFile | readAny | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER
	everything = writeAny | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK
)

// portRule is struct landlock_net_port_attr.
type portRule struct {
	access uint64
	port   uint64
}

const ruleNetPort = 2

func become(s Spec) error {
	path, err := exec.LookPath(s.Command)
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return err
	}
	if s.Term != "" {
		if err := errors.Join(os.Setenv("TERM", s.Term), os.Unsetenv("CI")); err != nil {
			return err
		}
	}
	// The rights are given up by a thread, and the thread that gave them up is
	// the one that becomes the program.
	runtime.LockOSThread()
	if err := restrictPaths(s); err != nil {
		return err
	}
	if err := restrictCalls(); err != nil {
		return err
	}
	return unix.Exec(path, append([]string{s.Command}, s.Args...), os.Environ())
}

func restrictPaths(s Spec) error {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || abi < minABI {
		return fmt.Errorf("%w: its kernel offers Landlock %d and %d is needed", ErrUnsupported, int(abi), minABI)
	}
	attr := unix.LandlockRulesetAttr{
		Handled_access_fs:  everything,
		Handled_access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
		Scoped:             unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL,
	}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0) //nolint:gosec // The kernel reads the structure.
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	rules := int(fd) //nolint:gosec // A descriptor.
	defer func() { _ = unix.Close(rules) }()
	allow := func(paths []string, dir, file uint64) error {
		for _, p := range paths {
			if err := allowPath(rules, p, dir, file); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		return nil
	}
	if err := allow(s.Read, readAny, readFile); err != nil {
		return err
	}
	if err := allow(s.Write, writeAny, writeFile); err != nil {
		return err
	}
	if s.Port != 0 {
		r := portRule{access: unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, port: uint64(s.Port)}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, ruleNetPort, uintptr(unsafe.Pointer(&r)), 0, 0, 0); errno != 0 { //nolint:gosec // The kernel reads the structure.
			return fmt.Errorf("landlock_add_rule: %w", errno)
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

func allowPath(rules int, path string, dir, file uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		// Not every machine has every directory, and one that is not there
		// allows nothing.
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	attr := unix.LandlockPathBeneathAttr{Allowed_access: file, Parent_fd: int32(fd)} //nolint:gosec // A descriptor.
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		attr.Allowed_access = dir
	}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(rules), unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&attr)), 0, 0, 0); errno != 0 { //nolint:gosec // The kernel reads the structure.
		return errno
	}
	return nil
}

// The offsets in struct seccomp_data. An argument is 64 bits, and both machines
// here keep the low half first.
const (
	offNr   = 0
	offArch = 4
	offArgs = 16
)

func arg(n uint32) uint32 { return offArgs + 8*n }

const (
	load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	and  = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
	jeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	jge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
	ret  = unix.BPF_RET | unix.BPF_K
)

func deny(e unix.Errno) uint32 { return unix.SECCOMP_RET_ERRNO | uint32(e) }

// restrictCalls closes what Landlock leaves open. It rules files and TCP. It
// does not rule other sockets, such as the one Docker listens on or a datagram
// to a name server, and it does not rule who owns a file or may read it.
func restrictCalls() error {
	prog := filter()
	f := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}                                                        //nolint:gosec // A few dozen instructions.
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&f)), 0, 0); err != nil { //nolint:gosec // The kernel reads the structure.
		return fmt.Errorf("seccomp: %w", err)
	}
	return nil
}

func filter() []unix.SockFilter {
	op := func(code uint16, k uint32) unix.SockFilter { return unix.SockFilter{Code: code, K: k} }
	jump := func(code uint16, k uint32, yes, no uint8) unix.SockFilter {
		return unix.SockFilter{Code: code, K: k, Jt: yes, Jf: no}
	}
	prog := []unix.SockFilter{
		op(load, offArch), jump(jeq, auditArch, 1, 0), op(ret, unix.SECCOMP_RET_KILL_PROCESS),
		op(load, offNr),
		// A second numbering of the same calls, which would pass every test below.
		jump(jge, 0x40000000, 0, 1), op(ret, unix.SECCOMP_RET_KILL_PROCESS),
	}
	// on runs a body for one call, with that call's number loaded before and
	// loaded again after it.
	on := func(nr uint32, body ...unix.SockFilter) {
		prog = append(prog, jump(jeq, nr, 0, uint8(len(body)+1))) //nolint:gosec // A body is a few instructions.
		prog = append(prog, body...)
		prog = append(prog, op(load, offNr))
	}
	refuse := func(e unix.Errno, nrs ...uint32) {
		for _, nr := range nrs {
			prog = append(prog, jump(jeq, nr, 0, 1), op(ret, deny(e)))
		}
	}
	// These name files by path and Landlock does not look at them. They answer
	// that it is done, so that a program which tidies up after itself does not
	// look broken for it.
	refuse(0, ownership...)
	// A second way to make every call there is.
	refuse(unix.ENOSYS, unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER)
	// A program that left its session would outlive the check that started it.
	refuse(unix.EPERM, unix.SYS_SETSID)
	// Only TCP, which is the one thing the port above rules.
	on(unix.SYS_SOCKET,
		op(load, arg(0)), jump(jeq, unix.AF_INET, 2, 0), jump(jeq, unix.AF_INET6, 1, 0), op(ret, deny(unix.EACCES)),
		op(load, arg(1)), op(and, 0xf), jump(jeq, unix.SOCK_STREAM, 1, 0), op(ret, deny(unix.EACCES)),
		op(load, arg(2)), jump(jeq, 0, 2, 0), jump(jeq, unix.IPPROTO_TCP, 1, 0), op(ret, deny(unix.EACCES)),
	)
	// Data sent with the opening of a connection is not a connect. A newer
	// Landlock rules it as one, and then this is said twice.
	fast := func(nr, n uint32) {
		on(nr, op(load, arg(n)), op(and, unix.MSG_FASTOPEN), jump(jeq, 0, 1, 0), op(ret, deny(unix.EACCES)))
	}
	fast(unix.SYS_SENDTO, 3)
	fast(unix.SYS_SENDMSG, 2)
	fast(unix.SYS_SENDMMSG, 3)
	on(unix.SYS_SETSOCKOPT,
		op(load, arg(1)), jump(jeq, unix.IPPROTO_TCP, 0, 3),
		op(load, arg(2)), jump(jeq, unix.TCP_FASTOPEN_CONNECT, 0, 1), op(ret, deny(unix.EACCES)),
	)
	return append(prog, op(ret, unix.SECCOMP_RET_ALLOW))
}
