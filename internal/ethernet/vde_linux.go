//go:build linux && cgo && !android

package ethernet

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <errno.h>
#include <stdlib.h>
#include <sys/types.h>

struct vdeconn;
struct vde_open_args { int port; char *group; mode_t mode; };

// libvdeplug ABI v1. Load the runtime library only for a selected VDE port.
typedef struct {
	void *lib;
	struct vdeconn *conn;
	ssize_t (*recv)(struct vdeconn *, void *, size_t, int);
	ssize_t (*send)(struct vdeconn *, const void *, size_t, int);
	int (*close)(struct vdeconn *);
	int data;
	int control;
} msx_vde;

static int open_vde(char *path, int port, char *group, mode_t mode, msx_vde *v) {
	v->lib = dlopen("libvdeplug.so.3", RTLD_NOW | RTLD_LOCAL);
	if (!v->lib) return ENOSYS;
	struct vdeconn *(*open)(char *, char *, int, struct vde_open_args *) =
		dlsym(v->lib, "vde_open_real");
	int (*datafd)(struct vdeconn *) = dlsym(v->lib, "vde_datafd");
	int (*ctlfd)(struct vdeconn *) = dlsym(v->lib, "vde_ctlfd");
	v->recv = dlsym(v->lib, "vde_recv");
	v->send = dlsym(v->lib, "vde_send");
	v->close = dlsym(v->lib, "vde_close");
	int error = ENOSYS;
	if (!open || !datafd || !ctlfd || !v->recv || !v->send || !v->close) goto fail;
	struct vde_open_args args = {port, group, mode};
	v->conn = open(path, "VSXNova", 1, &args);
	if (!v->conn) {
		error = errno;
		goto fail;
	}
	v->data = datafd(v->conn);
	v->control = ctlfd(v->conn);
	if (v->data >= 0 && v->control >= 0) return 0;
	v->close(v->conn);
	error = EINVAL;
fail:
	dlclose(v->lib);
	return error;
}

static ssize_t recv_vde(msx_vde *v, void *buf, size_t size) {
	ssize_t n = v->recv(v->conn, buf, size, 0);
	return n < 0 ? -errno : n;
}

static ssize_t send_vde(msx_vde *v, void *buf, size_t size) {
	ssize_t n = v->send(v->conn, buf, size, 0);
	return n < 0 ? -errno : n;
}

static void close_vde(msx_vde *v) {
	v->close(v->conn);
	dlclose(v->lib);
}
*/
import "C"

import (
	"os"
	"unsafe"

	"go.one-one.info/vsxnova/internal/localize"
	"golang.org/x/sys/unix"
)

type vdeLink struct {
	native        *C.msx_vde
	data, control *os.File
	controlDone   chan struct{}
}

func openVDE(opts VDEOptions) (frameLink, error) {
	var path, group *C.char
	if opts.Socket != "" {
		path = C.CString(opts.Socket)
		defer C.free(unsafe.Pointer(path))
	}
	if opts.Group != "" {
		group = C.CString(opts.Group)
		defer C.free(unsafe.Pointer(group))
	}
	native := new(C.msx_vde)
	if errno := unix.Errno(C.open_vde(path, C.int(opts.Port), group, C.mode_t(opts.Mode), native)); errno != 0 {
		if errno == unix.ENOSYS {
			return nil, localize.New("libvdeplug.so.3 is unavailable or incompatible")
		}
		return nil, localize.Errorf("VDE switch %q: %w", opts.Socket, errno)
	}
	data, err := pollFile(native.data, "VDE frames")
	if err != nil {
		C.close_vde(native)
		return nil, err
	}
	control, err := pollFile(native.control, "VDE control")
	if err != nil {
		data.Close()
		C.close_vde(native)
		return nil, err
	}
	v := &vdeLink{native: native, data: data, control: control, controlDone: make(chan struct{})}
	go v.watchControl()
	return v, nil
}

func pollFile(original C.int, name string) (*os.File, error) {
	// The native library keeps ownership of the original descriptor.
	fd, err := unix.FcntlInt(uintptr(original), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (v *vdeLink) watchControl() {
	defer close(v.controlDone)
	// The switch sends EOF on its control socket when its port disappears.
	var buf [1]byte
	_, _ = v.control.Read(buf[:])
	_ = v.data.Close()
}

func (v *vdeLink) Recv(buf []byte) (int, error) {
	return v.transfer(buf, false)
}

func (v *vdeLink) Send(buf []byte) (int, error) {
	return v.transfer(buf, true)
}

func (v *vdeLink) transfer(buf []byte, send bool) (int, error) {
	conn, err := v.data.SyscallConn()
	if err != nil {
		return 0, err
	}
	waitReady := conn.Read
	if send {
		waitReady = conn.Write
	}
	var n C.ssize_t
	err = waitReady(func(uintptr) bool {
		for {
			if send {
				n = C.send_vde(v.native, unsafe.Pointer(&buf[0]), C.size_t(len(buf)))
			} else {
				n = C.recv_vde(v.native, unsafe.Pointer(&buf[0]), C.size_t(len(buf)))
			}
			if n != -C.ssize_t(unix.EINTR) {
				return n != -C.ssize_t(unix.EAGAIN)
			}
		}
	})
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, unix.Errno(-n)
	}
	return int(n), nil
}

func (v *vdeLink) Close() error {
	_ = v.control.Close()
	<-v.controlDone
	// The control watcher closes the poll descriptor and joins any native
	// transfer still using it before releasing the library connection.
	C.close_vde(v.native)
	return nil
}
