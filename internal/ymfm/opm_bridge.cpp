#include "opm_bridge.h"
#include "ymfm_opm.h"

#include <algorithm>
#include <limits>

namespace {
constexpr uint64_t no_timer = std::numeric_limits<uint64_t>::max();
}

struct ymopm final : ymfm::ymfm_interface {
    explicit ymopm(bool is_opp) : opp(is_opp), fm(*this)
    {
        fm.reset();
    }

    void ymfm_sync_mode_write(uint8_t value) override
    {
        writing_mode = true;
        m_engine->engine_mode_write(value);
        writing_mode = false;
    }

    void ymfm_set_timer(uint32_t timer, int32_t clocks) override
    {
        if (clocks < 0) {
            timers[timer] = no_timer;
            return;
        }
        if (opp && timer == 1) {
            clocks *= 2;
            if (writing_mode) {
                // ymfm shortens the first period by the current YM2151
                // prescaler phase. Replace it with the YM2164 phase.
                const int phase = int(generated & 31);
                clocks += YMOPM_CLOCKS_PER_SAMPLE * (2 * (phase & 15) - phase);
            }
        }
        timers[timer] = now + uint64_t(clocks) * YMOPM_CLOCK_TICKS;
    }

    void ymfm_set_busy_end(uint32_t clocks) override
    {
        busy_end = now + uint64_t(clocks) * YMOPM_CLOCK_TICKS;
    }

    bool ymfm_is_busy() override { return now < busy_end; }
    void ymfm_update_irq(bool asserted) override { irq = asserted; }
    uint64_t deadline() const { return std::min(timers[0], timers[1]); }
    ymopm_state state() const { return { deadline(), irq }; }

    void expire_timer(unsigned timer)
    {
        timers[timer] = no_timer;
        m_engine->engine_timer_expired(timer);
    }

    const bool opp;
    bool irq = false, writing_mode = false;
    uint64_t now = 0, generated = 0, busy_end = 0;
    uint64_t timers[2] = { no_timer, no_timer };
    ymfm::ym2151 fm;
};

ymopm *ymopm_new(bool opp) { return new ymopm(opp); }
void ymopm_delete(ymopm *chip) { delete chip; }

ymopm_state ymopm_run(ymopm *chip, uint64_t tick, int16_t *samples)
{
    uint64_t sample_tick = (chip->generated + 1) * YMOPM_SAMPLE_TICKS;
    for (uint64_t next = std::min(chip->deadline(), sample_tick); next <= tick;
         next = std::min(chip->deadline(), sample_tick)) {
        chip->now = next;
        for (unsigned timer = 0; timer < 2; ++timer) {
            if (chip->timers[timer] == next)
                chip->expire_timer(timer);
        }
        if (sample_tick == next) {
            ymfm::ym2151::output_data output;
            chip->fm.generate(&output);
            output.clamp16();
            *samples++ = int16_t(output.data[0]);
            *samples++ = int16_t(output.data[1]);
            ++chip->generated;
            sample_tick += YMOPM_SAMPLE_TICKS;
        }
    }
    chip->now = tick;
    return chip->state();
}

ymopm_state ymopm_write(ymopm *chip, uint8_t address, uint8_t value)
{
    if (chip->opp && address < 8) {
        // The YM2164 reserves these addresses for undocumented functions.
        chip->ymfm_set_busy_end(YMOPM_CLOCKS_PER_SAMPLE);
    } else {
        chip->fm.write_address(chip->opp && address == 9 ? 1 : address);
        chip->fm.write_data(value);
    }
    return chip->state();
}

uint8_t ymopm_status(ymopm *chip) { return chip->fm.read_status(); }
