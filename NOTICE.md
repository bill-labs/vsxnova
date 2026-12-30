# Embedded C-BIOS

The builtin profile ships the VSXNova build of C-BIOS 0.29. The firmware
manifest records the source revision, assembler and ROM checksums. The
copyright, redistribution terms and disclaimer accompany the ROMs in
[firmware/cbios/NOTICE.txt](firmware/cbios/NOTICE.txt).

# Keyboard GRAPH identities

The shared keyboard GRAPH identities derive from C-BIOS scancodes_us.asm.
Their source and binary distribution notice follows.

Copyright (c) 2008 Eric Boon.  All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions
are met:
1. Redistributions of source code must retain the above copyright
   notice, this list of conditions and the following disclaimer.
2. Redistributions in binary form must reproduce the above copyright
   notice, this list of conditions and the following disclaimer in the
   documentation and/or other materials provided with the distribution.

THIS SOFTWARE IS PROVIDED BY THE AUTHOR ``AS IS'' AND ANY EXPRESS OR
IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES
OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE DISCLAIMED.
IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY DIRECT, INDIRECT,
INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT
NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF
THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
# Image and device adapters

W5100 sockets use [SagerNet gVisor](https://github.com/SagerNet/gvisor),
under Apache-2.0. The user Ethernet backend links libslirp; its upstream C
sources retain their LICENSE and COPYRIGHT and the Go binding is
GPL-3.0-or-later under COPYING.GO. The XSA decoder retains attribution to
Alex Wulms/XelaSoft for the original format decoder.

The device-free MIDI engine and bindings are GPL-3.0-or-later. Optional
desktop builds link the host's FluidSynth library (LGPL-2.1-or-later).
No SoundFont is bundled.

# Spin FV-1 DSP

The FV-1 execution core incorporates Roth Amplification Ltd's FV1SDK at
`cdfdeaf7e222576f4f9eb4824e46400b35995b1b`, with the hardware-conformance
fixes from the modified FV1SDK at
`594d53aab35ecd417c44bb09f29f52978f3e8404` (2026-12-20). The SDK source, original MPL 2.0
license, GPL combination terms and source provenance are provided in
[internal/fv1](internal/fv1/README.md).

Darky can load the optional factory bank from a ROM collection. Spin
Semiconductor's seven published programs retain the Spin Semiconductor
Open Reverb License. The sources, authors, build instructions and
redistribution information accompany the
external FV-1 bank.
