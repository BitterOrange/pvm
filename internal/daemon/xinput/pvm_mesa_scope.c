/*
 * pvm_mesa_scope.c - keep Mesa GL version overrides scoped to Chromium/Electron.
 *
 * When pvm runs a Chromium/Electron app with --gpu gl on virgl, it sets
 * MESA_GL_VERSION_OVERRIDE=3.3COMPAT and MESA_GLSL_VERSION_OVERRIDE=330 because
 * virgl exposes OpenGL 2.1 while Chromium's GPU process requires 3.3. Child
 * processes launched by the app (such as xdg-open, gio, firefox-esr, snap,
 * snap-confine, or shells) inherit the environment; Firefox in particular
 * enables Hardware WebRender when it sees OpenGL 3.3 and renders black/colored
 * blocks on virgl.
 *
 * This constructor runs in every process loaded with LD_PRELOAD. If the
 * binary sits next to v8_context_snapshot.bin (Chromium/Electron, including
 * --type=gpu-process), it leaves the environment intact. Otherwise it unsets
 * the Mesa overrides and strips itself (and gtk-nocsd for snap/snap-confine)
 * from LD_PRELOAD so further descendants run cleanly.
 */
#define _GNU_SOURCE
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int is_delim(char c) {
    return c == ':' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f';
}

static const char *base_name(const char *p) {
    const char *slash = strrchr(p, '/');
    return slash ? slash + 1 : p;
}

static int is_snap_binary(const char *exe) {
    const char *b = base_name(exe);
    return strcmp(b, "snap") == 0 || strcmp(b, "snap-confine") == 0;
}

static int should_drop_preload(const char *entry, int drop_nocsd) {
    const char *b = base_name(entry);
    if (strncmp(b, "pvm-mesa-scope-", 15) == 0) {
        return 1;
    }
    if (drop_nocsd && (strcmp(b, "libgtk-nocsd.so.0") == 0 || strcmp(b, "libgtk3-nocsd.so.0") == 0)) {
        return 1;
    }
    return 0;
}

static void strip_preload(int drop_nocsd) {
    const char *orig = getenv("LD_PRELOAD");
    if (!orig || !*orig) {
        return;
    }
    size_t len = strlen(orig);
    char *copy = (char *)malloc(len + 1);
    char *out = (char *)malloc(len + 1);
    if (!copy || !out) {
        free(copy);
        free(out);
        return;
    }
    memcpy(copy, orig, len + 1);

    size_t out_len = 0;
    char *p = copy;
    while (*p) {
        while (*p && is_delim(*p)) {
            p++;
        }
        if (!*p) {
            break;
        }
        char *start = p;
        while (*p && !is_delim(*p)) {
            p++;
        }
        char saved = *p;
        *p = '\0';
        if (!should_drop_preload(start, drop_nocsd)) {
            size_t elen = (size_t)(p - start);
            if (out_len > 0) {
                out[out_len++] = ':';
            }
            memcpy(out + out_len, start, elen);
            out_len += elen;
        }
        if (saved == '\0') {
            break;
        }
        p++;
    }
    out[out_len] = '\0';

    if (out_len == 0) {
        unsetenv("LD_PRELOAD");
    } else {
        setenv("LD_PRELOAD", out, 1);
    }

    free(copy);
    free(out);
}

__attribute__((constructor))
static void pvm_mesa_scope_init(void) {
    char exe[PATH_MAX];
    ssize_t n = readlink("/proc/self/exe", exe, sizeof(exe) - 1);
    if (n <= 0 || (size_t)n >= sizeof(exe)) {
        return;
    }
    exe[n] = '\0';

    const char *slash = strrchr(exe, '/');
    if (slash) {
        size_t dir_len = (size_t)(slash - exe);
        char snap[PATH_MAX];
        int written;
        if (dir_len == 0) {
            written = snprintf(snap, sizeof(snap), "/v8_context_snapshot.bin");
        } else {
            written = snprintf(snap, sizeof(snap), "%.*s/v8_context_snapshot.bin", (int)dir_len, exe);
        }
        if (written > 0 && (size_t)written < sizeof(snap) && access(snap, F_OK) == 0) {
            return;
        }
    }

    unsetenv("MESA_GL_VERSION_OVERRIDE");
    unsetenv("MESA_GLSL_VERSION_OVERRIDE");
    strip_preload(is_snap_binary(exe));
}
