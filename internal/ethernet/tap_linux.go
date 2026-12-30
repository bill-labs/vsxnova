//go:build linux && !android

package ethernet

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"go.one-one.info/vsxnova/internal/localize"
	"go.one-one.info/tap-driver/tap"
	"golang.org/x/sys/unix"
)

func openTap(opts TapOptions) (frameLink, error) {
	if opts.FD != nil {
		fd, err := unix.FcntlInt(uintptr(*opts.FD), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		return adoptTap(fd)
	}
	if opts.Bridge != "" || opts.Helper != "" {
		return bridgeTap(opts.Bridge, opts.Helper)
	}
	name := opts.Interface
	if name == "" {
		name = "tap%d"
	}
	device, err := tap.Open(name)
	if err != nil {
		return nil, err
	}
	if err := tapScript(opts.Script, device.Name()); err != nil {
		return nil, errors.Join(err, device.Close())
	}
	return &tapDevice{TAP: device, down: opts.DownScript}, nil
}

type tapDevice struct {
	*tap.TAP
	down string
}

func (t *tapDevice) Close() error {
	return errors.Join(tapScript(t.down, t.Name()), t.TAP.Close())
}

func tapScript(path, iface string) error {
	if path == "" || path == "no" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, iface)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return localize.Errorf("TAP script %s for %s: %w", path, iface, err)
	}
	return nil
}

type tapFile struct{ *os.File }

func (t tapFile) Recv(buf []byte) (int, error) { return t.Read(buf) }
func (t tapFile) Send(buf []byte) (int, error) { return t.Write(buf) }

// adoptTap owns fd whether setup succeeds or fails. The link exchanges full
// Ethernet frames without a TUN packet information header or virtio header.
func adoptTap(fd int) (frameLink, error) {
	req, err := unix.NewIfreq("")
	if err == nil {
		err = unix.IoctlIfreq(fd, unix.TUNGETIFF, req)
	}
	if err == nil && req.Uint16()&(unix.IFF_TAP|unix.IFF_NO_PI|unix.IFF_VNET_HDR) != unix.IFF_TAP|unix.IFF_NO_PI {
		err = localize.New("expected a TAP descriptor with IFF_NO_PI and without IFF_VNET_HDR")
	}
	if err == nil {
		err = unix.SetNonblock(fd, true)
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return tapFile{os.NewFile(uintptr(fd), req.Name())}, nil
}

func bridgeTap(bridge, helper string) (frameLink, error) {
	if bridge == "" {
		bridge = "br0"
	}
	if helper == "" {
		for _, path := range []string{"qemu-bridge-helper", "/usr/lib/qemu/qemu-bridge-helper", "/usr/libexec/qemu-bridge-helper"} {
			if resolved, err := exec.LookPath(path); err == nil {
				helper = resolved
				break
			}
		}
		if helper == "" {
			return nil, localize.New("qemu-bridge-helper is unavailable; set helper=PATH")
		}
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fds[0])
	if err := unix.SetsockoptTimeval(fds[0], unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Sec: 10}); err != nil {
		_ = unix.Close(fds[1])
		return nil, err
	}
	child := os.NewFile(uintptr(fds[1]), "bridge helper")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper, "--br="+bridge, "--fd=3")
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	err = cmd.Start()
	_ = child.Close()
	if err != nil {
		return nil, err
	}
	fd, recvErr := receiveTapFD(fds[0])
	if err := errors.Join(cmd.Wait(), recvErr, ctx.Err()); err != nil {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
		return nil, localize.Errorf("TAP bridge helper for %s: %w", bridge, err)
	}
	return adoptTap(fd)
}

func receiveTapFD(socket int) (int, error) {
	var data [1]byte
	control := make([]byte, unix.CmsgSpace(4))
	var size, flags int
	for {
		var err error
		_, size, flags, _, err = unix.Recvmsg(socket, data[:], control, unix.MSG_CMSG_CLOEXEC)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return -1, err
		}
		break
	}
	messages, err := unix.ParseSocketControlMessage(control[:size])
	if err != nil {
		return -1, err
	}
	var fds []int
	for _, message := range messages {
		rights, err := unix.ParseUnixRights(&message)
		if err == nil {
			fds = append(fds, rights...)
		}
	}
	if len(fds) == 1 && flags&unix.MSG_CTRUNC == 0 {
		return fds[0], nil
	}
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
	return -1, localize.New("bridge helper did not return one TAP descriptor")
}
