// SPDX-License-Identifier: GPL-3.0-or-later
#include "limiter.h"
#include <algorithm>
#include <cmath>
#include <memory>
#include "signalsmith-basics/limiter.h"
#include "signalsmith-dsp/rates.h"

namespace {
constexpr int channels = 2;
constexpr int block = VSXNOVA_LIMITER_BLOCK;
constexpr int oversampling = 4;
constexpr double ceilingDB = -2.0;
constexpr double lookAheadMS = 5.0;
constexpr double releaseMS = 40.0;

#if defined(__aarch64__)
// The filters apply the same taps to both channels. Pack independent
// accumulators in two lanes so each channel still sums in tap order.
using StereoLanes = double __attribute__((vector_size(16)));

struct FIRSample {
    StereoLanes lanes;

    FIRSample() = default;
    FIRSample(double value) : lanes{value, value} {}
    FIRSample(double left, double right) : lanes{left, right} {}
    explicit FIRSample(StereoLanes value) : lanes(value) {}

    FIRSample &operator+=(FIRSample value) {
        lanes += value.lanes;
        return *this;
    }

    FIRSample &operator*=(double value) {
        lanes *= value;
        return *this;
    }
};

inline FIRSample operator+(FIRSample left, FIRSample right) {
    return FIRSample(left.lanes + right.lanes);
}

inline FIRSample operator*(FIRSample left, FIRSample right) {
    return FIRSample(left.lanes * right.lanes);
}

constexpr int firChannels = 1;
#else
using FIRSample = double;
constexpr int firChannels = channels;
#endif

struct StereoOversampler {
    using FIR = signalsmith::rates::Oversampler2xFIR<FIRSample>;
    FIR first{firChannels, block, 32, 0.455};
    FIR second{firChannels, block * 2, 16, 0.455};

    double *operator[](int channel) {
#if defined(__aarch64__)
        return planar[channel];
#else
        return second[channel];
#endif
    }

    void up(const float *stereo, int frames) {
#if defined(__aarch64__)
        FIRSample input[block];
        for (int i = 0; i < frames; ++i)
            input[i] = FIRSample(stereo[2 * i], stereo[2 * i + 1]);
        first.upChannel(0, input, frames);
        second.upChannel(0, first[0], frames * 2);

        const auto *high = second[0];
        for (int i = 0; i < frames * oversampling; ++i) {
            planar[0][i] = high[i].lanes[0];
            planar[1][i] = high[i].lanes[1];
        }
#else
        double *input[channels] = {planar[0], planar[1]};
        for (int i = 0; i < frames; ++i) {
            input[0][i] = stereo[2 * i];
            input[1][i] = stereo[2 * i + 1];
        }
        first.up(input, frames);
        second.up(first, frames * 2);
#endif
    }

    void down(float *stereo, int frames) {
#if defined(__aarch64__)
        auto *high = second[0];
        for (int i = 0; i < frames * oversampling; ++i)
            high[i] = FIRSample(planar[0][i], planar[1][i]);
        second.downChannel(0, first[0], frames * 2);

        FIRSample output[block];
        first.downChannel(0, output, frames);
        for (int i = 0; i < frames; ++i) {
            stereo[2 * i] = static_cast<float>(output[i].lanes[0]);
            stereo[2 * i + 1] = static_cast<float>(output[i].lanes[1]);
        }
#else
        double *output[channels] = {planar[0], planar[1]};
        second.down(first, frames * 2);
        first.down(output, frames);
        for (int i = 0; i < frames; ++i) {
            stereo[2 * i] = static_cast<float>(output[0][i]);
            stereo[2 * i + 1] = static_cast<float>(output[1][i]);
        }
#endif
    }

private:
#if defined(__aarch64__)
    double planar[channels][block * oversampling];
#else
    double planar[channels][block];
#endif
};
}

struct vsxnova_limiter {
    signalsmith::basics::LimiterDouble limiter{20};
    StereoOversampler resampler;
    int tailFrames = 0;
    int tailRemaining = 0;
    bool quiet = true;

    bool configure(int rate) {
        limiter.outputLimit = std::pow(10.0, ceilingDB / 20);
        limiter.attackMs = lookAheadMS;
        limiter.releaseMs = releaseMS;
        limiter.linkChannels = 1;
        if (!limiter.configure(rate * oversampling, block * oversampling, channels))
            return false;
        // Full FIR histories in both directions plus the limiter's delay.
        tailFrames = 2 * resampler.first.latency() + resampler.second.latency()
            + (limiter.latencySamples() + oversampling - 1) / oversampling;
        return true;
    }

    void process(float *stereo, int frames) {
        const bool silent = std::all_of(stereo, stereo + frames * channels,
            [](float sample) { return sample == 0; });
        if (!silent) {
            quiet = false;
            tailRemaining = tailFrames;
        } else if (quiet) {
            return;
        } else if (tailRemaining == 0) {
            // Both resamplers and the lookahead delay now contain silence.
            // Continue releasing gain until it is effectively at unity for
            // float PCM. Reset the settled envelope once, then skip the DSP.
            const auto &envelopes = limiter.channelEnvelopes;
            if (std::all_of(envelopes.begin(), envelopes.end(),
                    [](const auto &envelope) { return envelope.released >= 1 - 1e-12; })) {
                limiter.reset();
                quiet = true;
            } else {
                for (int channel = 0; channel < channels; ++channel)
                    std::fill_n(resampler[channel], frames * oversampling, 0.0);
                limiter.process(resampler, frames * oversampling);
            }
            return;
        } else {
            tailRemaining = std::max(tailRemaining - frames, 0);
        }
        resampler.up(stereo, frames);
        limiter.process(resampler, frames * oversampling);
        resampler.down(stereo, frames);
    }
};

vsxnova_limiter *vsxnova_limiter_open(int rate) {
    try {
        auto p = std::make_unique<vsxnova_limiter>();
        if (p->configure(rate))
            return p.release();
    } catch (...) {
        // C callers handle initialization failure.
    }
    return nullptr;
}

void vsxnova_limiter_close(vsxnova_limiter *p) {
    delete p;
}

double vsxnova_limiter_latency(const vsxnova_limiter *p) {
    const double lookAhead = p->limiter.latencySamples() / double(oversampling);
    return lookAhead + p->resampler.first.latency() + p->resampler.second.latency() / 2;
}

void vsxnova_limiter_process(vsxnova_limiter *p, float *stereo, int frames) {
    p->process(stereo, frames);
}
