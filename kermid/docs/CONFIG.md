# kermid configuration reference

A configuration directory (`--configpath`, default `/etc/kermid`) holds:

```
_types.csv        named field types
_common.csv       rows applied to every node (Airios common block 40000-40131)
products.csv      which file to load for which node
hass.cfg          Home Assistant discovery rules
<vendor>/<node>.csv   register files
```

Run `kermid check --configpath DIR` after every change.

## General CSV rules

- One record per line. Fields can be quoted (`"a,b"`). Surrounding spaces are trimmed.
- `#` starts a comment line.
- `#@ key=value key=value` sets **file metadata**:
  - `circuit`: the default circuit for rows with an empty circuit column
  - `status`: e.g. confirmed, untested; shown by `info` and in MQTT `_info`
  - `source`: free text
- `!include other.csv` includes a file, relative to the including file. Its metadata is ignored.
- A trailing comment column may contain unquoted commas.

## Register files

```
# circuit,name,address,type,access,poll,values,factor,min,max,uom,hass,comment
,temp_outdoor,41013,temp,r,30,,,,,,,Outdoor air
,bypass_temp,42009,tempset,rw,300,,,18,30,,,Bypass indoor temperature
,chimney_mode,41023,onoff,r,10,,,,,,,Chimney mode active
,r41001,41001,u16,r,30,,,,,,diag,Unknown
```

| Column | Meaning |
|---|---|
| `circuit` | Empty = the file's circuit (`#@ circuit=`, else products.csv, else the file name). Set it to split one node into several circuits |
| `name` | `[A-Za-z0-9_.-]+`, unique per circuit. Used in topics and commands |
| `address` | Register address as sent on the wire (`41013` or `0xA035`); no 40001 offset is applied |
| `type` | Built-in type or a name from `_types.csv` (see below) |
| `access` | `r` (default), `rw`, `w` |
| `poll` | Empty = `--polldefault`; `0` = read once at start; `-` = only on demand; `30` = seconds; `5m` = Go duration |
| `values` | Enum map `0=off;1=on;…` (keys decimal or `0x` hex). Entries `N=-` mark raw values that mean "unavailable" |
| `factor` | Multiplier (`0.1`) or divider (`/10`) applied to the raw number |
| `min`, `max` | Allowed range for writes, in scaled units. **Required for writable numeric rows** |
| `uom` | Unit of measurement |
| `hass` | `;`-separated flags (`diag`, `binary`, `skip` = no HA entity, `secret` = never sent to MQTT at all (command port only), `sensor`, `number`, `select`, `switch`, `text`, `button`) and raw discovery fields (`device_class=signal_strength`). A value of `-` removes a field |
| `comment` | Free text |

Values from a named type (values, factor, uom, hass) are used when the row leaves the column empty.

### Built-in types

| Type | Registers | Meaning |
|---|---|---|
| `u16`, `s16` | 1 | unsigned / signed 16 bit |
| `u8h`, `u8l` | 1 | high / low byte |
| `u32le`, `s32le` | 2 | 32 bit, **low word first** (Airios convention) |
| `u32be`, `s32be` | 2 | 32 bit, high word first |
| `f32le`, `f32be` | 2 | IEEE float, low / high word first. NaN = unavailable |
| `bf16` | 1 | upper 16 bits of a float32 (Airios 420xx setpoints on VMD-17RPS01) |
| `strN` | N | ASCII, 2 chars per register, NUL/space padded |
| `bits:O[:L]` | 1 | L bits (default 1) from bit O. Writes read-modify-write the register |

### Named types (`_types.csv`)

```
# name,type,values,factor,uom,hass,comment
temp,f32le,,,°C,,Airios float temperature
onoff,u16,0=off;1=on,,,binary,
rh,u16,0xEF=-;0xF0=-;0xFF=-,,%,,Humidity with error markers
```

A named type may build on another named type defined earlier in the file.

## `_common.csv`

These rows are added to every discovered node, taking that node's circuit. A product file overrides a
common row by defining the same name.

## `products.csv`

```
# product_id,name,file,circuit,comment
0x0001C83A,,vasco/vmd-17rps01.csv,vmd,Kermi D275 ventilation unit (Vasco, VMD-17RPS01)
,BRDG-*,airios/bridge-generic.csv,bridge,Any other Airios bridge
```

A node is identified by its product id (registers 40002-40003, u32le) and product name (40011+).
Lines matching the id win. Otherwise the first name glob that matches is used. `circuit` overrides
the file's circuit. When two nodes end up with the same circuit, the second becomes `<circuit>.<unit>`.
`--unitconfig 2=file.csv:circuit` overrides everything for one unit.

## `hass.cfg`

```
<conditions> => <assignments>
uom=°C                 => device_class=temperature state_class=measurement
access=rw values=*     => component=select
flag=diag              => entity_category=diagnostic enabled_by_default=false
```

- **Conditions** (all must hold; omit them to match everything): `type`, `base`, `uom`, `access`, `flag`,
  `values`, `name`, `circuit`, `product`. Values are case-insensitive globs; `*` means non-empty and `-` means empty.
- **Assignments** become discovery fields. `component` picks the HA platform (`sensor`, `binary_sensor`,
  `switch`, `number`, `select`, `text`, `button`). A value of `-` removes a field. Quote values
  that contain spaces.
- All matching rules apply in order, and later ones override earlier ones. The row's own `hass` column wins over all of them.
- kermid fills in the rest itself: `state_topic`, `command_topic` (writable rows), `min`/`max`/`step` (number),
  `options` (select), `payload_on/off` (binary_sensor, switch; taken from the enum names of 1 and 0),
  `unit_of_measurement`, `device`, `availability` and `unique_id`.
  `state_class` is only kept for sensors, and `device_class` for sensors and numbers, unless the row sets them explicitly.

## Airios conventions worth knowing

- Every node, the bridge included, is a Modbus unit. Common block: 40000 RF address (u32le), 40002
  product id (u32le), 40004 software version, 40011 product name (str10), 40100 seconds since the
  node was last heard, 40101 RF comm status, 40102 battery, 40103 fault.
- Device data lives at 41000+ and settings at 42000+. For each data register `R`, register `R+10000`
  holds a value status: bits 0-6 = age, bit 7 = age in hours, bits 12-13 = source (`--status`).
- Exception 5 (*acknowledge*) means the bridge has no value for that register yet. kermid keeps
  polling. Some registers return it forever on some models.
- Exception 2 on a single register means it doesn't exist; kermid stops polling that row. Inside a block it
  only means "something in this block": kermid then switches those rows to single reads.
- Exception 10 means there is no such node.
- The bridge lists its bound nodes at 43901 (count) and 43902+ (unit ids). `--scan auto` uses that list.
