/*
 * pvm_xinput.c: LD_PRELOAD helper for Xtigervnc that exposes a virtual
 * XInput 2.2 XIDirectTouch touchscreen ("PVM Touchscreen") fed over a
 * private AF_UNIX SOCK_DGRAM socket ($PVM_TOUCH_SOCK).
 *
 * Keeping the touchscreen inside the X server reaches every X11 client
 * (including strictly confined snaps such as Ubuntu's Firefox) and enables
 * native 1:1 continuous touch scrolling, pinch-zoom, text-selection handles,
 * and long-press menus.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <pthread.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

typedef unsigned long Atom;
typedef struct ValuatorMask ValuatorMask;
typedef int (*DeviceProc)(void *dev, int what);

static struct {
    void **serverClient;
    void *(*AddInputDevice)(void *client, DeviceProc proc, int autoStart);
    int (*ActivateDevice)(void *dev, int sendevent);
    int (*EnableDevice)(void *dev, int sendevent);
    Atom (*MakeAtom)(const char *string, unsigned len, int makeit);
    void (*AssignTypeAndName)(void *dev, Atom type, const char *name);
    int (*InitPointerDeviceStruct)(void *dev, uint8_t *map, int numButtons, Atom *btn_labels,
                                   void *controlProc, int numMotionEvents, int numAxes, Atom *axes_labels);
    void (*InitValuatorAxisStruct)(void *dev, int axnum, Atom label, int minval, int maxval,
                                   int resolution, int min_res, int max_res, int mode);
    int (*InitTouchClassDeviceStruct)(void *dev, unsigned int max_touches, unsigned int mode, unsigned int num_axes);
    ValuatorMask *(*valuator_mask_new)(int num_valuators);
    void (*valuator_mask_zero)(ValuatorMask *mask);
    void (*valuator_mask_set_double)(ValuatorMask *mask, int valuator, double data);
    void (*QueueTouchEvents)(void *dev, int type, uint32_t ddx_touchid, int flags, const ValuatorMask *mask);
    void (*mieqProcessInputEvents)(void);
    int (*SetNotifyFd)(int fd, void (*notify)(int fd, int ready, void *data), int mask, void *data);
    void *NoopDDA;
} fn;

#define DEVICE_INIT 0
#define Absolute 1
#define XIDirectTouch 1
#define XI_TouchBegin 18
#define XI_TouchUpdate 19
#define XI_TouchEnd 20
#define X_NOTIFY_READ 1
#define MAX_ACTIVE_TOUCHES 32

struct TouchPacket {
    uint8_t op;      /* 1=begin, 2=update, 3=end, 4=reset all active */
    uint8_t pad[3];
    uint32_t touch_id;
    double nx;       /* normalized [0.0, 1.0) across live X screen width */
    double ny;       /* normalized [0.0, 1.0) across live X screen height */
};

struct ActiveTouch {
    uint32_t id;
    double vx;
    double vy;
};

static pthread_t g_main_tid;
static int g_is_xserver = 0;
static int g_init_done = 0;
static void *g_dev = NULL;
static ValuatorMask *g_mask = NULL;
static struct ActiveTouch g_active[MAX_ACTIVE_TOUCHES];
static int g_active_count = 0;

static int find_active(uint32_t id) {
    for (int i = 0; i < g_active_count; i++) {
        if (g_active[i].id == id) {
            return i;
        }
    }
    return -1;
}

static double clamp_axis(double n) {
    /* Xorg scale_to_desktop maps [min, max+1) -> [0, screen_size). */
    double v = n * 65536.0;
    if (v < 0.0) {
        return 0.0;
    }
    if (v > 65535.999) {
        return 65535.999;
    }
    return v;
}

static void queue_touch(int xi_type, uint32_t id, double vx, double vy) {
    fn.valuator_mask_zero(g_mask);
    fn.valuator_mask_set_double(g_mask, 0, vx);
    fn.valuator_mask_set_double(g_mask, 1, vy);
    fn.QueueTouchEvents(g_dev, xi_type, id, 0, g_mask);
}

static int touch_dev_proc(void *dev, int what) {
    if (what == DEVICE_INIT) {
        uint8_t map[4] = {0, 1, 2, 3};
        Atom btn_labels[3] = {
            fn.MakeAtom("Button Left", 11, 1),
            fn.MakeAtom("Button Middle", 13, 1),
            fn.MakeAtom("Button Right", 12, 1),
        };
        Atom axes_labels[2] = {
            fn.MakeAtom("Abs MT Position X", 17, 1),
            fn.MakeAtom("Abs MT Position Y", 17, 1),
        };
        if (!fn.InitPointerDeviceStruct(dev, map, 3, btn_labels, fn.NoopDDA, 256, 2, axes_labels)) {
            return 1;
        }
        fn.InitValuatorAxisStruct(dev, 0, axes_labels[0], 0, 65535, 10000, 0, 10000, Absolute);
        fn.InitValuatorAxisStruct(dev, 1, axes_labels[1], 0, 65535, 10000, 0, 10000, Absolute);
        if (!fn.InitTouchClassDeviceStruct(dev, 16, XIDirectTouch, 2)) {
            return 1;
        }
    }
    return 0;
}

static void on_sock_ready(int fd, int ready, void *data) {
    (void)ready;
    (void)data;
    if (!g_dev || !g_mask) {
        return;
    }
    struct TouchPacket pkt;
    int processed = 0;
    while (recv(fd, &pkt, sizeof(pkt), MSG_DONTWAIT) == (ssize_t)sizeof(pkt)) {
        if (pkt.op == 4) {
            for (int i = 0; i < g_active_count; i++) {
                queue_touch(XI_TouchEnd, g_active[i].id, g_active[i].vx, g_active[i].vy);
                processed = 1;
            }
            g_active_count = 0;
            continue;
        }
        double vx = clamp_axis(pkt.nx);
        double vy = clamp_axis(pkt.ny);
        int idx = find_active(pkt.touch_id);
        if (pkt.op == 1) {
            if (idx >= 0) {
                g_active[idx].vx = vx;
                g_active[idx].vy = vy;
                queue_touch(XI_TouchUpdate, pkt.touch_id, vx, vy);
                processed = 1;
            } else if (g_active_count < MAX_ACTIVE_TOUCHES) {
                g_active[g_active_count].id = pkt.touch_id;
                g_active[g_active_count].vx = vx;
                g_active[g_active_count].vy = vy;
                g_active_count++;
                queue_touch(XI_TouchBegin, pkt.touch_id, vx, vy);
                processed = 1;
            }
        } else if (pkt.op == 2) {
            if (idx >= 0) {
                g_active[idx].vx = vx;
                g_active[idx].vy = vy;
                queue_touch(XI_TouchUpdate, pkt.touch_id, vx, vy);
                processed = 1;
            }
        } else if (pkt.op == 3) {
            if (idx >= 0) {
                g_active[idx] = g_active[--g_active_count];
                queue_touch(XI_TouchEnd, pkt.touch_id, vx, vy);
                processed = 1;
            }
        }
    }
    if (processed) {
        fn.mieqProcessInputEvents();
    }
}

#define LOAD_SYM(name)                                                                                                 \
    do {                                                                                                               \
        fn.name = dlsym(RTLD_DEFAULT, #name);                                                                          \
        if (!fn.name) {                                                                                                \
            return;                                                                                                    \
        }                                                                                                              \
    } while (0)

__attribute__((constructor)) static void pvm_xinput_ctor(void) {
    g_main_tid = pthread_self();
    LOAD_SYM(serverClient);
    LOAD_SYM(AddInputDevice);
    LOAD_SYM(ActivateDevice);
    LOAD_SYM(EnableDevice);
    LOAD_SYM(MakeAtom);
    LOAD_SYM(AssignTypeAndName);
    LOAD_SYM(InitPointerDeviceStruct);
    LOAD_SYM(InitValuatorAxisStruct);
    LOAD_SYM(InitTouchClassDeviceStruct);
    LOAD_SYM(valuator_mask_new);
    LOAD_SYM(valuator_mask_zero);
    LOAD_SYM(valuator_mask_set_double);
    LOAD_SYM(QueueTouchEvents);
    LOAD_SYM(mieqProcessInputEvents);
    LOAD_SYM(SetNotifyFd);
    LOAD_SYM(NoopDDA);
    /* Keep child helpers spawned by Xtigervnc (such as sh/xkbcomp) clean. */
    unsetenv("LD_PRELOAD");
    g_is_xserver = 1;
}

static void pvm_xinput_setup(void) {
    const char *env_path = getenv("PVM_TOUCH_SOCK");
    if (!env_path || !*env_path) {
        return;
    }
    char sock_path[sizeof(((struct sockaddr_un *)0)->sun_path)];
    size_t len = strlen(env_path);
    unsetenv("PVM_TOUCH_SOCK");
    if (len >= sizeof(sock_path)) {
        return;
    }
    memcpy(sock_path, env_path, len + 1);

    unlink(sock_path);
    int fd = socket(AF_UNIX, SOCK_DGRAM | SOCK_NONBLOCK | SOCK_CLOEXEC, 0);
    if (fd < 0) {
        return;
    }
    struct sockaddr_un addr;
    memset(&addr, 0, sizeof(addr));
    addr.sun_family = AF_UNIX;
    memcpy(addr.sun_path, sock_path, len + 1);
    if (bind(fd, (struct sockaddr *)&addr, sizeof(addr)) < 0) {
        close(fd);
        return;
    }
    chmod(sock_path, 0600);

    void *dev = fn.AddInputDevice(*fn.serverClient, touch_dev_proc, 1);
    if (!dev) {
        close(fd);
        unlink(sock_path);
        return;
    }
    fn.AssignTypeAndName(dev, fn.MakeAtom("TOUCHSCREEN", 11, 1), "PVM Touchscreen");
    if (fn.ActivateDevice(dev, 1) != 0 || !fn.EnableDevice(dev, 1)) {
        close(fd);
        unlink(sock_path);
        return;
    }
    ValuatorMask *mask = fn.valuator_mask_new(2);
    if (!mask) {
        close(fd);
        unlink(sock_path);
        return;
    }
    g_mask = mask;
    g_dev = dev;
    fn.SetNotifyFd(fd, on_sock_ready, X_NOTIFY_READ, NULL);
}

int epoll_wait(int epfd, struct epoll_event *events, int maxevents, int timeout) {
    static int (*real_epoll_wait)(int, struct epoll_event *, int, int) = NULL;
    if (!real_epoll_wait) {
        real_epoll_wait = dlsym(RTLD_NEXT, "epoll_wait");
    }
    if (g_is_xserver && !g_init_done && pthread_equal(pthread_self(), g_main_tid)) {
        g_init_done = 1;
        pvm_xinput_setup();
    }
    return real_epoll_wait(epfd, events, maxevents, timeout);
}
