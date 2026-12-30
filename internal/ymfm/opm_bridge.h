#ifndef VSXNOVA_YMOPM_BRIDGE_H
#define VSXNOVA_YMOPM_BRIDGE_H

#include <stdbool.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define YMOPM_CLOCK_TICKS 16
#define YMOPM_CLOCKS_PER_SAMPLE 64
#define YMOPM_SAMPLE_TICKS (YMOPM_CLOCK_TICKS * YMOPM_CLOCKS_PER_SAMPLE)

typedef struct ymopm ymopm;
typedef struct {
    uint64_t deadline;
    bool irq;
} ymopm_state;

ymopm *ymopm_new(bool opp);
void ymopm_delete(ymopm *chip);
ymopm_state ymopm_run(ymopm *chip, uint64_t tick, int16_t *samples);
ymopm_state ymopm_write(ymopm *chip, uint8_t address, uint8_t value);
uint8_t ymopm_status(ymopm *chip);

#ifdef __cplusplus
}
#endif

#endif
