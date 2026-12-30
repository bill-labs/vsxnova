#ifndef VSXNOVA_YMOPNA_BRIDGE_H
#define VSXNOVA_YMOPNA_BRIDGE_H

#include <stdbool.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define YMOPNA_SAMPLE_CLOCKS 48
#define YMOPNA_RHYTHM_ROM_SIZE 8192

typedef struct ymopna ymopna;
typedef struct {
    uint64_t deadline;
    bool irq;
} ymopna_state;

typedef struct {
    ymopna_state state;
    uint8_t value;
} ymopna_read_result;

ymopna *ymopna_new(const uint8_t *rhythm_rom);
void ymopna_delete(ymopna *chip);
ymopna_state ymopna_run(ymopna *chip, uint64_t cycle, int32_t *samples);
ymopna_state ymopna_write(ymopna *chip, uint8_t port, uint8_t value);
ymopna_read_result ymopna_read(ymopna *chip, uint8_t port);

#ifdef __cplusplus
}
#endif

#endif
