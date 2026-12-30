// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef VSXNOVA_AUDIO_LIMITER_H
#define VSXNOVA_AUDIO_LIMITER_H

#ifdef __cplusplus
extern "C" {
#endif

enum { VSXNOVA_LIMITER_BLOCK = 512 };
typedef struct vsxnova_limiter vsxnova_limiter;
vsxnova_limiter *vsxnova_limiter_open(int rate);
void vsxnova_limiter_close(vsxnova_limiter *p);
double vsxnova_limiter_latency(const vsxnova_limiter *p);
void vsxnova_limiter_process(vsxnova_limiter *p, float *stereo, int frames);

#ifdef __cplusplus
}
#endif

#endif
