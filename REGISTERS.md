# Register map: Airios BRDG-02EM23 + VMD-17RPS01 (Kermi (Vasco) D275)

All registers are holding registers read with FC03. The address is the literal PDU address.
Confidence: **C** = confirmed against the app or by a controlled change, **L** = from pyairios layout,
**H** = hypothesis, **?** = unknown.
Rows marked **❓** are open questions, collected [below](#open-questions).

## Open questions

Help is welcome, see [CONTRIBUTING.md](CONTRIBUTING.md). **Do not write to any of these registers.**

| ❓ | Registers | Question |
|---|---|---|
| Bypass status | 41001, 41009, 41019-41022 (candidates) | Which register shows whether the bypass is open? Compare in warm weather: outdoor above about 15 °C, indoor above the setpoint |
| Pre-heater status | the same candidates | Which register shows that the pre-heater is on? Log through a frost night |
| Unknown temperature | 41007-41008 | Which sensor is this? |
| Unknown value | 41009-41010 | What jumped to 93.05 when chimney mode ended? |
| Unknown settings | 42008, 42010, 42012, 42015 | Not shown in the app. Is 42015 a nominal flow? |
| Untested writes | 41502, 41503, and 42xxx other than 42004 | Expected to work like 41501 and 42004, not confirmed |
| Signal strength | 40109 | Is it really the RF signal in dBm? |
| Build date | 40009-40010 | How is it encoded? |
| Unknown common registers | 40021, 40022, 40024-40033, 40041, 40104, 40110 | What are they? |

Encodings:
- `u16` / `s16`: one register.
- `f32 LW`: float32 across two registers, **low word first** (`struct.pack(">HH", hi, lo)`).
- `bf16`: the **upper half of a float32** in one register: `struct.unpack(">f", struct.pack(">HH", reg, 0))`.
  Used by the 420xx temperature setpoints (the following register is separate, usually 0).
- `str`: 2 ASCII chars per register, big-endian, NUL-padded.

## Common block (both units)

| Reg | Type | Name | Unit 1 (gateway) | Unit 2 (D275) | Conf. |
|---|---|---|---|---|---|
| 40000-40001 | u32 LW | RF address / serial | per device | per device | L, matches the device sticker and USB serial |
| 40002-40003 | u32 LW | Product ID | 0x0001C848 | 0x0001C83A | L |
| 40004 | u16 | Software version | 65331 | 3865 | L |
| 40005 | u16 | OEM number | 102 | 102 | L |
| 40006 | u16 | RF capabilities | 65278 | 65535 | L |
| 40007-40008 | u32 | Manufacture date (`DD MM YYYY`) | n/a (0xFFFF) | n/a | L |
| 40009-40010 | u32 | Software build date | 2023, 3846 | n/a | ❓ L (decoding unverified) |
| 40011-40020 | str | Product name | `BRDG-02EM23` | `VMD-17RPS01` | C |
| 40021 | u16 | ? (copy of product ID low word) | | 51258 | ❓ ? |
| 40022 | u16 | ? | | 1 | ❓ ? |
| 40023 | u16 | Customer product ID | 51272 | (invalid) | L |
| 40024-40033 | | ? | | 0 | ❓ ? |
| 40041 | u16 | ? | | 8 | ❓ ? |
| 40100 | u16 | **Seconds since last RF message** | | 7 … 600+ | L + C (resets on a change) |
| 40101 | u16 | RF comm status (0 ok, 1 = nothing for 30 min) | | 0 | L |
| 40102 | u16 | Battery status (0xFFFF = no battery) | | 65535 | L |
| 40103 | u16 | Fault status (0 = none) | | 0 | L |
| 40104, 40110 | u16 | ? | | 0 | ❓ ? |
| 40109 | s16 | **RF signal strength, dBm?** | | -46 … -35 | ❓ H |
| 40120 | u16 | RF stats index (R/W) | | 255 | L |
| 40121-40131 | | RF stats (exception 5 here) | | n/a | L |

## Unit 2, live data (41000+)

Live values are read-only: FC06/FC16 writes to 41013 were rejected with exception 2 (2026-12-01).

Status register for each `R` is at `R + 10000` (`age = s & 0x7F`, in seconds, or hours if bit 7 is set;
`flags = (s >> 8) & 0xCF`; `source = (s >> 12) & 0x03`).

| Reg | Type | Meaning | Observed | Conf. |
|---|---|---|---|---|
| 41000 | | always exception 5 | | |
| 41001 | u16 | ? (bypass/heater candidate) | 0 | ❓ ? |
| 41002 | | always exception 5 | | |
| 41003 | u16 | **Current ventilation mode**: 1 low, 2 medium, 3 high, 4 holiday, 5 party, 24 auto | 24 | C (2026-12-01) |
| 41004 | u16 | **Timer minutes remaining** (0 = no timer) | 0 | C |
| 41005 | u16 | **Exhaust fan %** (pairs with 42007 "High mode exhaust" in the airflow fit) | 39 → 94 → 36 (chimney) → 78 | C |
| 41006 | u16 | **Supply fan %** (pairs with 42000 "High mode supply") | 39 → 93 → 78 (chimney) → 76 | C |
| 41007-41008 | f32 LW | Temperature, unknown sensor | 20.83 → 19.44 | ❓ ? |
| 41009-41010 | f32 LW | Unknown; jumped 21.11 → **93.05** when chimney mode ended (heater element? not a temperature?) | 20.55 → 21.11 → 93.05 | ❓ ? |
| 41011-41012 | f32 LW | **Extract air from house ("home-to-out")** | 19.23 → 19.54 (app 19.5) | C |
| 41013-41014 | f32 LW | **Outdoor air ("out-to-home")** | 9.18 → 8.62 → 7.76 | C |
| 41015-41016 | f32 LW | **Exhaust air ("out-from-home")** | 13.07 → 12.87 → 11.93 → 8.38 (chimney, app 8.5) | C |
| 41017-41018 | f32 LW | **Supply air into house ("home-from-out")** | 19.23 → 19.12 (app 19) | C |
| 41019-41022 | u16 | ? (bypass/heater candidates) | 0 | ❓ ? |
| 41023 | u16 | **Chimney mode active** (0/1) | 0 → 1 (activated in app, 5 min), → 0 by its own timer | C |
| 41500 | u16 rw | **Requested ventilation mode** (the app writes it too): 2 low, 3 medium, 4 high, 5 auto, 6 holiday, 7 party; 1 accepted but no effect. Exception 5 until first set. Chimney and Timer are not reachable here | 5 | C (writes confirmed in the app) |
| 41501 / 41502 / 41503 | u16 w | **Timer Low / Medium / High** for N minutes (write-only, reads give exception 2). 41501 confirmed; the app's Timer = High 30 min | | C (41501) |
| 41504 | u16 w | **Chimney mode** for N minutes (app: 0-85, steps of 5); **0 stops it** (write-only) | | C |
| 41505-41510, 41550-41552 | | Do not exist, even as write-only (writes answer exception 2). The command block is 41500-41504; there is no bypass command | | C |

### Derived: airflow (m³/h)

`airflow = (R41005 × R42007 + R41006 × R42000) / 200`, i.e. the mean of the two fan flows,
where each fan flow = fan % × its max flow / 100.

| App | 41005 / 41006 | Formula |
|---|---|---|
| 87.7 (normal) | 39 / 39 | 87.75 |
| 210.4 (high) | 94 / 93 | 210.40 |
| 126.1 (chimney) | 36 / 78 | 126.15 |

The unbalanced chimney point shows the pairing: 41005 goes with 42007 (high exhaust, 235) and 41006
with 42000 (high supply, 215); the other pairing gives 130.35. So the app's airflow is
(supply flow + exhaust flow) / 2. Chimney mode runs supply 78% / exhaust 36% (house over-pressure).
The observed "normal" 39/39 doesn't match any preset because the fans are also driven by the 0-10 V input.

## Unit 2, settings (42000+)

Labels match the vendor app's ventilation settings screen and were confirmed with
single-register diffs: changing low exhaust 30→25, holiday exhaust 20→25 and party supply 75→70 in
the app changed exactly 42004, 42017 and 42018. Changes made in the app show up within ~15 s.
Writable with FC06: **confirmed** for 42004 (25 → 30, read back and shown in the app). Other settings registers are very likely writable the same way but are untested.

| Reg | Type | App label | Unit / app range | Example value | Conf. |
|---|---|---|---|---|---|
| 42000 | u16 | High mode supply | m³/h | 215 | C |
| 42001-42002 | | invalid (exception 2) | | | |
| 42003 | u16 | Low mode supply | % | 30 | C |
| 42004 | u16 | Low mode exhaust | % | 25 | C (diff) |
| 42005 | u16 | Medium mode supply | % | 45 | C |
| 42006 | u16 | Medium mode exhaust | % | 60 | C |
| 42007 | u16 | High mode exhaust | m³/h | 235 | C |
| 42008 | u16 | ? | | 0 | ❓ ? |
| 42009 | bf16 | Bypass (summer night ventilation): indoor temperature | °C, 18…30 | 18 | C (diff 18→30→18) |
| 42010 | u16 | ? | | 0 | ❓ ? |
| 42011 | bf16 | Frost protection: outside temperature to switch on electrical pre-heater | °C, -5…-3 | -3 | C (diff -3→-5→-3) |
| 42012 | u16 | ? | | 0 | ❓ ? |
| 42013 | bf16 | Frost protection: min supply temperature | °C, 7…12 | 11 | C (app shows 11) |
| 42014 | u16 | Filter notification: after | days | 365 | C |
| 42015 | u16 | ? (not in the app) | | 275 | ❓ ? |
| 42016 | u16 | Holiday mode supply | % | 20 | C |
| 42017 | u16 | Holiday mode exhaust | % | 25 | C (diff) |
| 42018 | u16 | Party mode supply | % | 70 | C (diff) |
| 42019 | u16 | Party mode exhaust | % | 75 | C |

Percent settings are relative to the high mode flows (42000 for supply, 42007 for exhaust).

## Unit 1, gateway

Common block above. pyairios's BRDG-02R13 map puts more registers at 41015+ (time, uptime),
41998-42001 (serial parity, stop bits, baud, Modbus ID), 42100-42105 (RF load), and 43000+
(binding, node list). See `kermid/configs/airios/brdg-02em23.csv` for the ones present.
**Don't write binding, reset or serial-config registers.**
