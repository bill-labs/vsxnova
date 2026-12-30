# Yamaha OPM, OPP and OPNA

The `ymfm*` sources are the unmodified OPM and OPN subsets of
[ymfm 7c148285](https://github.com/aaronsgiles/ymfm/tree/7c14828549bcfc0fde5347aa32518eb25386d68b).
The upstream BSD 3-Clause terms and attribution are in `LICENSE.ymfm`.

The bridge drives ymfm on the MSX master clock. It models the YM2164's
longer Timer B period and moved LFO test register using the same FM engine.
[YM2164 hardware notes](https://map.grauw.nl/resources/sound/yamaha_ym2164.php)

The OPNA bridge clocks the YM2608 at 8 MHz, hosts its 8 KiB rhythm ROM
and 256 KiB ADPCM DRAM, and exposes the chip's four bus ports.
[Yamaha application manual](https://csclub.uwaterloo.ca/~pbarfuss/YM2608J_Translated.PDF)
