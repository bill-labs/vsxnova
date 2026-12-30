//go:build cgo && (linux || darwin || windows)

// Package mpg123 binds the optional host library for the MP3MSX cartridge.
package mpg123

/*
#cgo linux LDFLAGS: -ldl
#include <stddef.h>
#include <sys/types.h>
#ifdef _WIN32
#include <windows.h>
typedef HMODULE library;
#define LOAD(name) LoadLibraryExA(name, NULL, LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
#define SYMBOL(lib, name) GetProcAddress(lib, name)
#define UNLOAD(lib) FreeLibrary(lib)
#else
#include <dlfcn.h>
typedef void *library;
#define LOAD(name) dlopen(name, RTLD_NOW | RTLD_LOCAL)
#define SYMBOL(lib, name) dlsym(lib, name)
#define UNLOAD(lib) dlclose(lib)
#endif

typedef struct mpg123_handle mpg123_handle;
static struct {
	int (*mpg123_init)(void);
	mpg123_handle *(*mpg123_new)(const char *, int *);
	void (*mpg123_delete)(mpg123_handle *);
	int (*mpg123_close)(mpg123_handle *);
	int (*mpg123_open_feed)(mpg123_handle *);
	int (*mpg123_feed)(mpg123_handle *, const unsigned char *, size_t);
	int (*mpg123_framebyframe_next)(mpg123_handle *);
	int (*mpg123_framebyframe_decode)(mpg123_handle *, off_t *, unsigned char **, size_t *);
	int (*mpg123_getformat)(mpg123_handle *, long *, int *, int *);
	int (*mpg123_framedata)(mpg123_handle *, unsigned long *, unsigned char **, size_t *);
	int (*mpg123_format_none)(mpg123_handle *);
	int (*mpg123_format)(mpg123_handle *, long, int, int);
	int (*mpg123_param)(mpg123_handle *, int, long, double);
} api;

enum {
	ADD_FLAGS = 2, REMOVE_FLAGS = 13, RESYNC_LIMIT = 14,
	QUIET = 0x20, GAPLESS = 0x40, IGNORE_STREAM_LENGTH = 0x1000,
	SKIP_ID3V2 = 0x2000, SIGNED_16 = 0xd0, MONO_STEREO = 3,
	NEED_MORE = -10, NEW_FORMAT = -11, DONE = -12
};

static int load_decoder(void) {
	const char *names[] = {
#if defined(_WIN32)
		"libmpg123-0.dll", "libmpg123.dll", "mpg123.dll",
#elif defined(__APPLE__)
		"libmpg123.0.dylib", "/opt/homebrew/lib/libmpg123.0.dylib",
		"/usr/local/lib/libmpg123.0.dylib",
#else
		"libmpg123.so.0", "libmpg123.so",
#endif
		NULL
	};
	for (int i = 0; names[i]; i++) {
		library lib = LOAD(names[i]);
		if (!lib) continue;
#define BIND(fn) if (!(api.fn = (__typeof__(api.fn))SYMBOL(lib, #fn))) goto incompatible
		BIND(mpg123_init);
		BIND(mpg123_new);
		BIND(mpg123_delete);
		BIND(mpg123_close);
		BIND(mpg123_open_feed);
		BIND(mpg123_feed);
		BIND(mpg123_framebyframe_next);
		BIND(mpg123_framebyframe_decode);
		BIND(mpg123_getformat);
		BIND(mpg123_framedata);
		BIND(mpg123_format_none);
		BIND(mpg123_format);
		BIND(mpg123_param);
#undef BIND
		if (api.mpg123_init() == 0) return 1;
	incompatible:
		UNLOAD(lib);
	}
	return 0;
}

static mpg123_handle *new_decoder(void) {
	mpg123_handle *h = api.mpg123_new(NULL, NULL);
	if (!h) return NULL;
	if (api.mpg123_format_none(h) != 0) goto fail;
	const long rates[] = {8000, 11025, 12000, 16000, 22050, 24000, 32000, 44100, 48000};
	for (size_t i = 0; i < sizeof(rates)/sizeof(*rates); ++i) {
		if (api.mpg123_format(h, rates[i], MONO_STEREO, SIGNED_16) != 0) goto fail;
	}
	if (api.mpg123_param(h, REMOVE_FLAGS, GAPLESS, 0) != 0 ||
	    api.mpg123_param(h, ADD_FLAGS, QUIET | IGNORE_STREAM_LENGTH | SKIP_ID3V2, 0) != 0 ||
	    api.mpg123_param(h, RESYNC_LIMIT, -1, 0) != 0 ||
	    api.mpg123_open_feed(h) != 0) goto fail;
	return h;
fail:
	api.mpg123_delete(h);
	return NULL;
}

static int reset_decoder(mpg123_handle *h) {
	api.mpg123_close(h);
	return api.mpg123_open_feed(h);
}

static void feed_decoder(mpg123_handle *h, const unsigned char *p, size_t n) {
	api.mpg123_feed(h, p, n);
}

static void delete_decoder(mpg123_handle *h) { api.mpg123_delete(h); }

static int decode_frame(mpg123_handle *h, unsigned char **pcm, size_t *bytes,
                        long *rate, int *channels, unsigned long *header) {
	for (;;) {
		int result = api.mpg123_framebyframe_next(h);
		if (result == NEED_MORE || result == DONE) return 0;
		if (result != 0 && result != NEW_FORMAT) return -1;
		// The raw header is available only before decoding this frame.
		*header = 0;
		api.mpg123_framedata(h, header, NULL, NULL);
		if (api.mpg123_framebyframe_decode(h, NULL, pcm, bytes) != 0) return -1;
		if (*bytes != 0) break;
	}
	int encoding = 0;
	if (api.mpg123_getformat(h, rate, channels, &encoding) != 0 || encoding != SIGNED_16)
		return -1;
	return 1;
}

typedef struct {
	unsigned char *pcm;
	size_t bytes;
	long rate;
	int channels;
	unsigned long header;
	int status;
} decoded_frame;

static decoded_frame read_frame(mpg123_handle *h) {
	decoded_frame out = {0};
	out.status = decode_frame(h, &out.pcm, &out.bytes, &out.rate, &out.channels, &out.header);
	return out;
}
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"

	"go.one-one.info/vsxnova/audio"
)

var load = sync.OnceValue(func() bool { return C.load_decoder() != 0 })

func Available() bool { return load() }

type decoder struct {
	handle *C.mpg123_handle
	ready  bool
}

func New() (audio.MP3Decoder, error) {
	if !load() {
		return nil, errors.New("could not load libmpg123")
	}
	handle := C.new_decoder()
	if handle == nil {
		return nil, errors.New("could not initialize libmpg123")
	}
	return &decoder{handle: handle, ready: true}, nil
}

func (d *decoder) Feed(data []byte) {
	if d.ready && len(data) != 0 {
		C.feed_decoder(d.handle, (*C.uchar)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
	}
}

func (d *decoder) ReadFrame(dst []int16) (int, uint32, int, uint32) {
	if !d.ready {
		return 0, 0, 0, 0
	}
	frame := C.read_frame(d.handle)
	if frame.status < 0 {
		d.Reset()
	}
	if frame.status <= 0 || frame.bytes%2 != 0 || frame.bytes/2 > C.size_t(len(dst)) {
		return 0, 0, 0, 0
	}
	count := int(frame.bytes / 2)
	copy(dst, unsafe.Slice((*int16)(unsafe.Pointer(frame.pcm)), count))
	return count, uint32(frame.rate), int(frame.channels), uint32(frame.header)
}

func (d *decoder) Reset() { d.ready = d.handle != nil && C.reset_decoder(d.handle) == 0 }

func (d *decoder) Close() error {
	if d.handle != nil {
		C.delete_decoder(d.handle)
		d.handle, d.ready = nil, false
	}
	return nil
}
