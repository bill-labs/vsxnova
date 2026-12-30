# Astra6x8 MSX fonts

The two source faces under `astra/` were supplied by the user, who identified
these as AI-generated and dedicated them to the public domain on 2026-11-07.
See `astra/NOTICE.md` and the Unlicense text in `LICENSE`.

`scripts/generate-msx-font` copies the International face unchanged. The
Astra Cyrillic profile retains source ё/Ё at A3/B3 and all supplied
Ukrainian/Belarusian letters. Uppercase Ъ moves from FF to A0, replacing alpha;
FF is cleared because native cursor rendering uses that glyph as scratch.
This is private OEM page 0x10002, distinct from historical Yamaha and KOI8-R.
The historical OEM library tables remain available without alteration.

The source rasters and their hashes are retained in the repository. All three
session faces are installed at CGTABL in private copies of supported Panasonic ROMs
when constructing a machine. Locale changes require closing the applet and
launching another one. External original files are never rewritten by runtime.

## Western European extension

The DE/FR/IT face starts with Astra International and installs 25 project-authored
6x8 glyphs from `western-extension.json`: missing accented capitals, y acute,
Y diaeresis, OE/oe, capital sharp S, Euro and spacing acute/diaeresis. Explicit
bitmap rows and character identities are retained; the same generator records
the extension hash. These additions use the same Unlicense dedication. Original
Astra source files and the EN/Cyrillic faces are unchanged by this extension.

The resulting International Western page is private OEM 0x10003, distinct from
International, CP850 and Windows ANSI. Selected Greek/mathematical positions
are reassigned, so the corresponding legacy GRAPH identities may be unavailable
in this face. ASCII and block/line graphics retain their positions; FF stays
reserved for cursor scratch. Font and keyboard selection happens at machine
construction for supported Panasonic firmware, including the additions above.

## Japanese font

`japanese.bin` is the 2048-byte glyph data (eight bytes per glyph) assembled
from `src/font_jp.asm` at C-BIOS revision `dc19880fe699ba3047a5ce55e1909c263e7766dc`.
Its SHA-256 is `cc9603e53ee6392b0f489d66abfdac0656b7c06cf8470680c315c7514eafa622`.
BouKiCHi's BSD 2-Clause notice is reproduced in `../cbios/NOTICE.txt`. The
Astra license and generator above apply to the Astra faces.

## Keyboard GRAPH identities

The shared keyboard GRAPH identities derive from C-BIOS scancodes_us.asm.
Their source and binary distribution notice follows (the Astra bitmaps above
retain their independent public-domain dedication).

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
