package at

import (
	"io"
	"time"

	"golang.org/x/sys/unix"
)

type tty struct{ fd int }

// Open opens a modem port in raw mode.
func Open(path string) (*Port, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if t, err := unix.IoctlGetTermios(fd, unix.TCGETS); err == nil {
		t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
		t.Oflag &^= unix.OPOST
		t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
		t.Cflag = t.Cflag&^(unix.CSIZE|unix.PARENB) | unix.CS8 | unix.CREAD | unix.CLOCAL
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, t)
	}
	p := New(&tty{fd})
	p.late = true // whoever had the port last may have left a prompt open
	return p, nil
}

func (t *tty) Read(b []byte) (int, error) {
	for {
		fds := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}}
		if _, err := unix.Poll(fds, 1000); err != nil && err != unix.EINTR {
			return 0, err
		}
		n, err := unix.Read(t.fd, b)
		switch {
		case idle(err):
			if fds[0].Revents != 0 { // it said there was something: don't spin
				time.Sleep(20 * time.Millisecond)
			}
			continue
		case err != nil:
			return 0, err
		case n == 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0:
			return 0, io.EOF
		case n > 0:
			return n, nil
		}
	}
}

func (t *tty) Write(b []byte) (int, error) {
	sent := 0
	for sent < len(b) {
		n, err := unix.Write(t.fd, b[sent:])
		if err == unix.EAGAIN || err == unix.EINTR {
			fds := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLOUT}}
			_, _ = unix.Poll(fds, 1000)
			continue
		}
		if err != nil {
			return sent, err
		}
		sent += n
	}
	return sent, nil
}

func (t *tty) Close() error { return unix.Close(t.fd) }
