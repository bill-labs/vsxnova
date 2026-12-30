#include "opna_bridge.h"
#include "ymfm_opn.h"

#include <algorithm>
#include <array>
#include <limits>

namespace {
constexpr uint64_t no_timer = std::numeric_limits<uint64_t>::max();
constexpr uint32_t adpcm_ram_size = 256 * 1024;
}

struct ymopna final : ymfm::ymfm_interface {
    explicit ymopna(const uint8_t *rhythm_rom) : has_rhythm_rom(rhythm_rom != nullptr), chip(*this)
    {
        if (has_rhythm_rom)
            std::copy_n(rhythm_rom, rhythm.size(), rhythm.begin());
        chip.set_fidelity(ymfm::OPN_FIDELITY_MIN);
        chip.reset();
    }

    void ymfm_set_timer(uint32_t timer, int32_t clocks) override
    {
        timers[timer] = clocks < 0 ? no_timer : cycle + uint64_t(clocks);
    }

    void ymfm_set_busy_end(uint32_t clocks) override { busy_end = cycle + clocks; }
    bool ymfm_is_busy() override { return cycle < busy_end; }
    void ymfm_update_irq(bool asserted) override { irq = asserted; }

    uint8_t ymfm_external_read(ymfm::access_class type, uint32_t address) override
    {
        if (type == ymfm::ACCESS_ADPCM_A)
            return rhythm[address & (rhythm.size() - 1)];
        if (type == ymfm::ACCESS_ADPCM_B)
            return ram[address & (ram.size() - 1)];
        return 0xff; // Unconnected SSG I/O pins.
    }

    void ymfm_external_write(ymfm::access_class type, uint32_t address, uint8_t value) override
    {
        if (type == ymfm::ACCESS_ADPCM_B)
            ram[address & (ram.size() - 1)] = value;
    }

    uint64_t timer_deadline() const { return std::min(timers[0], timers[1]); }

    void expire_timer(unsigned timer)
    {
        timers[timer] = no_timer;
        m_engine->engine_timer_expired(timer);
    }

    uint64_t deadline() const
    {
        return adpcm_irq_active ? std::min(timer_deadline(), sample_cycle) : timer_deadline();
    }

    ymopna_state state() const { return { deadline(), irq }; }

    void refresh_status()
    {
        const uint8_t status = chip.read_status_hi();
        adpcm_irq_active = (status & 0x20) && (irq_enable & ~flag_control & 0x0c) != 0;
    }

    void generate(int32_t *samples)
    {
        ymfm::ym2608::output_data output;
        chip.generate(&output);
        // The YM2149 SSG leaves the chip separately. Mix it at a fixed
        // nominal level and remove the DC component of its unipolar signal.
        constexpr int64_t unit = 1 << 16;
        const int ssg = output.data[2] / 4;
        ssg_dc += (ssg * unit - ssg_dc) / 2200;
        const int centered = ssg - int(ssg_dc / unit);
        // Preserve the two digital DAC inputs and the independent analog
        // SSG signal for conversion and summation by the machine.
        for (int side = 0; side < 2; ++side)
            samples[side] = output.data[side];
        samples[2] = centered;
        if (adpcm_irq_active)
            refresh_status();
    }

    const bool has_rhythm_rom;
    bool irq = false, adpcm_irq_active = false;
    uint16_t address = 0;
    uint8_t irq_enable = 0x1f, flag_control = 0x1c;
    uint64_t cycle = 0, busy_end = 0, sample_cycle = YMOPNA_SAMPLE_CLOCKS;
    uint64_t timers[2] = { no_timer, no_timer };
    int64_t ssg_dc = 0;
    std::array<uint8_t, YMOPNA_RHYTHM_ROM_SIZE> rhythm{};
    std::array<uint8_t, adpcm_ram_size> ram{};
    ymfm::ym2608 chip;
};

ymopna *ymopna_new(const uint8_t *rhythm_rom) { return new ymopna(rhythm_rom); }
void ymopna_delete(ymopna *chip) { delete chip; }

ymopna_state ymopna_run(ymopna *board, uint64_t cycle, int32_t *samples)
{
    for (uint64_t next = std::min(board->timer_deadline(), board->sample_cycle);
         next <= cycle; next = std::min(board->timer_deadline(), board->sample_cycle)) {
        board->cycle = next;
        for (unsigned timer = 0; timer < 2; ++timer) {
            if (board->timers[timer] == next)
                board->expire_timer(timer);
        }
        if (board->sample_cycle == next) {
            board->generate(samples);
            samples += 3;
            board->sample_cycle += YMOPNA_SAMPLE_CLOCKS;
        }
    }
    board->cycle = cycle;
    return board->state();
}

ymopna_state ymopna_write(ymopna *board, uint8_t port, uint8_t value)
{
    if ((port & 1) == 0) {
        board->address = uint16_t(port & 2) << 7 | value;
    } else if ((board->address >> 8) == (port >> 1)) {
        if (board->address == 0x10 && !board->has_rhythm_rom)
            value |= 0x80; // Keep rhythm voices silent without their sample data.
        if (board->address == 0x29)
            board->irq_enable = value;
        if (board->address == 0x110 && !(value & 0x80))
            board->flag_control = value;
    }
    board->chip.write(port, value);
    if ((port & 1) != 0 && (board->address == 0x29 || board->address == 0x100 ||
                          board->address == 0x108 || board->address == 0x110))
        board->refresh_status();
    return board->state();
}

ymopna_read_result ymopna_read(ymopna *board, uint8_t port)
{
    const uint8_t value = board->chip.read(port);
    if (port == 3 && board->address == 0x108)
        board->refresh_status();
    return { board->state(), value };
}
