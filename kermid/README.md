# kermid

New here? Start with the [beginner's setup guide](../README.md). This page is the reference.

An [ebusd](https://github.com/john30/ebusd)-style daemon for ventilation units behind an
**Airios RF bridge**: Kermi (Vasco), Siber, ClimaRad, and other brands built on the Airios
868 MHz platform.

kermid talks Modbus to the bridge (over **USB** or **WiFi/TCP**), finds the RF devices bound
to it, loads their register maps from **CSV files**, and publishes them to **MQTT**
with **Home Assistant discovery**. It also has a command port (`kermid read/write/find/info`, like
`ebusctl`) and an optional Modbus TCP pass-through for your own tools.

- One static binary, no runtime dependencies: amd64, arm64, armv6/7 (any Raspberry Pi), mips/mipsle
  (OpenWrt routers), 386.
- All device knowledge lives in CSV files: add a product by adding a file, no code changes.
- Read-only by default. Writes need `--allow-write`, can be limited to a list of entries, are checked
  against min/max from the CSV, are read back after writing, and are logged.

```
 ventilation unit ))) 868 MHz ))) Airios bridge ──USB──► kermid ──MQTT──► Home Assistant
   (VMD-xxx node)                  (BRDG-xxx)      └─WiFi Modbus TCP┘  ├─ :8888 command port
                                                                       └─ :5020 Modbus pass-through (opt.)
```

## Supported devices

| Product id | Node | Product | File | Status |
|---|---|---|---|---|
| 0x0001C848 | BRDG-02EM23 | Airios RF gateway (USB + WiFi), shipped with Kermi (Vasco) D275 | `airios/brdg-02em23.csv` | confirmed |
| 0x0001C83A | VMD-17RPS01 | **Kermi (Vasco) D275** ventilation unit | `vasco/vmd-17rps01.csv` | confirmed (reads + writes) |
| 0x0001C849 | BRDG-02R13 | Airios RS485 RF gateway | `airios/brdg-02r13.csv` | untested |
| 0x0001C892 | VMD-02RPS78 | Siber DF Evo / DF Optima 2 | `siber/vmd-02rps78.csv` | untested |
| 0x0001C883 | VMD-07RPS13 | ClimaRad Ventura V1 | `climarad/vmd-07rps13.csv` | untested |
| 0x0001C83E | VMN-05LM02 | Siber 4-button remote | `siber/vmn-05lm02.csv` | untested |
| any `BRDG-*` | | other Airios bridges | `airios/bridge-generic.csv` | common block only |

The "untested" maps were ported from [pyairios](https://github.com/scabrero/pyairios)
(Apache-2.0). Unknown products still get the Airios common block (RF status, product id/name,
signal), and `kermid scan` helps you map the rest. See [Adding a product](#adding-a-product).

## Ways to connect

| | Path | Extra hardware | Vendor app keeps working | Notes |
|---|---|---|---|---|
| 1 | **USB** from the bridge into any Linux box (Raspberry Pi 3/4/5, Orange Pi, Radxa, Luckfox, thin client, OpenWrt router with `kmod-usb-acm`) | a small Linux box | **yes** (verified) | **Recommended.** The same cable also powers the bridge |
| 2 | USB into the Home Assistant host or a Proxmox VM/LXC (USB passthrough) | none | yes | If the bridge can sit near that host |
| 3 | **WiFi Modbus TCP** port 502 (`--device tcp:<bridge-ip>:502`) | none (bridge on a phone charger) | **no**: the app shows "Connection Failed" while kermid is connected | kermid keeps one connection open. On the D275 bridge, port 502 closed after the first session ended, so a smart plug on the bridge is a good recovery tool |
| 4 | ESP32-S3 + ESPHome `usb_uart` + `modbus_controller` | ~€10 board with 5 V on the OTG port | yes | Not provided by kermid. Possible, but unverified |
| | Vendor cloud, direct 868 MHz radio, wiring into the unit's board | | | Not supported (cloud isn't local; the RF protocol is unknown; the board exposes no bus) |

The BRDG-02EM23 shows up on USB as `10ac:010a "Honeywell Modbus"` (a CDC-ACM serial port, Modbus
RTU at 19200 8E1). The stable path is `/dev/serial/by-id/usb-Honeywell_Modbus_<serial>-if00`.

## Quick start (systemd)

```bash
# 1. get a binary: build (Go 1.25+) or take one from `make cross`
make build && sudo make install     # /usr/bin/kermid, /etc/kermid/*, units, udev rule, /etc/default/kermid

# 2. check what is connected (as a user in group dialout)
kermid identify --dump --configpath /etc/kermid

# 3. configure MQTT and the device
sudoedit /etc/default/kermid        # KERMID_DEVICE, KERMID_MQTTHOST, ...

# 4. run
sudo systemctl enable --now kermid
journalctl -u kermid -f
kermid info
```

`make install` never overwrites existing files in `/etc/kermid` or `/etc/default/kermid`.
After upgrading, copy updated CSVs over by hand.

`kermid.service` runs as an unprivileged dynamic user in group `dialout`, with access to
serial ports only. For two or more bridges, use `kermid@<name>.service` with
`/etc/default/kermid-<name>` (give each instance its own `KERMID_PORT` and `KERMID_MQTTTOPIC`).

## Quick start (Docker)

See the [setup guide](../README.md#setup) and `contrib/docker/`. Each release publishes
`ghcr.io/kacpergolasz/kermid` for amd64, arm64, armv7 and armv6. The image is built `FROM scratch`.
Inside the container, `identify` and `scan` must go through the running daemon:

```bash
docker compose exec kermid /kermid identify --device ctl:127.0.0.1:8888
```

## Command line

```
kermid [run] [options]            daemon (default)
kermid identify [--dump]          find nodes + matching files, optionally read everything once, exit
kermid scan                       list nodes (asks the bridge; --full probes every unit in --scanrange)
kermid scan --unit N --from A --to B [--out f.csv]   raw register sweep (for mapping new products)
kermid check                      validate the configuration directory
kermid read [-f] [-c circuit] name | write -c circuit name value | find [-v] [-c circuit] [name]
kermid info | raw <unit> <hexpdu> | ctl "<command>"   (talk to the daemon; KERMID_CTL=host:port)
```

Every option can also come from the environment as `KERMID_<OPTION>` (upper case, `-` → `_`).

The daemon opens the serial port exclusively. While it runs, `scan` and `identify` automatically
send their requests through its command port: `--device ctl:127.0.0.1:8888`, or `KERMID_CTL` for
another address. Pass `--device` to open a device directly instead. Over USB the bridge does not answer
at all for unit ids with no node behind them, so `scan --full` treats a timeout as "no node".

| Option | Default | Meaning |
|---|---|---|
| `--device` | `/dev/ttyACM0` | serial device (globs allowed), `tcp:host:port` (Modbus TCP) or `ctl:host:port` (a running kermid) |
| `--serial` | `19200,8E1` | baud and frame for serial devices |
| `--gap` / `--timeout` / `--retries` | `30ms` / `1.5s` / `1` | bus pacing and error handling |
| `--configpath` | `/etc/kermid` | configuration directory |
| `--scan` | `auto` | `auto`: identify `--units`, follow the bridge's node list (43901+), else scan `--scanrange`; `full`; `off` |
| `--units` / `--scanrange` | `1` / `1-32` | see above |
| `--unitconfig` | | force a file/circuit per unit: `2=vasco/vmd-17rps01.csv:vent` |
| `--pollinterval` / `--polldefault` | `1s` / `1m` | scheduler tick / poll for rows without a poll value |
| `--maxblock` | `32` | max registers per block read (`1` = single reads only) |
| `--status` | off | also read Airios value-status registers (+10000) and publish their age |
| `--allow-write` / `--write-allow` | off / all | enable writes / limit them to `circuit.name` globs (add `raw` to also allow `kermid raw` writes) |
| `--port` / `--localhost` | `8888` / `true` | command port (0 = off) / bind it to 127.0.0.1 only |
| `--modbus-listen` / `--modbus-listen-rw` | off / off | Modbus TCP pass-through, read-only unless `-rw` and `--allow-write` |
| `--mqtthost`, `--mqttport`, `--mqttuser`, `--mqttpass`, `--mqttclientid` | | broker (MQTT is off without `--mqtthost`) |
| `--mqttca`, `--mqttcert`, `--mqttkey`, `--mqttinsecure` | | TLS |
| `--mqtttopic` | `kermid/%circuit/%name` | topic template (`%circuit %name %unit %product`) |
| `--mqttjson` | off | JSON payloads `{"value":…,"read":…,"age":…}` instead of plain values |
| `--mqttretain` / `--mqttqos` / `--mqttrepublish` | `true` / `0` / `10m` | |
| `--mqtthass` / `--mqtthassprefix` | `true` / `homeassistant` | HA discovery |
| `--loglevel` / `--logareas` / `--logfile` / `--logjson` | `info` / `all` | areas: `main,bus,engine,mqtt,cmd` |

## MQTT

| Topic | Payload |
|---|---|
| `kermid/<circuit>/<name>` | value; published on change and every `--mqttrepublish` |
| `kermid/<circuit>/<name>/get` | publish anything: read now and publish |
| `kermid/<circuit>/<name>/set` | publish a value: validated write, read back, publish |
| `kermid/<circuit>/<name>/error` | error text of a failed get/set |
| `kermid/<circuit>/_info` | JSON node info (unit, product, RF address, file, status) |
| `kermid/global/running` | `true` / `false` (last will) |
| `kermid/global/signal` | bus up (`true`/`false`) |
| `kermid/global/version`, `uptime`, `scan` | |

Unavailable values (NaN temperature, `0xFFFF` "not present" markers, …) are published as an
empty string (plain) or `null` (JSON).

### Home Assistant

With `--mqtthass` (default on), every row becomes an entity on one HA device per Airios node
(the RF device is linked to its bridge via `via_device`). The default rules in `hass.cfg`:

- °C / % / m³/h / ppm sensors get device and state classes.
- Writable rows become `number`, `select` or `switch` entities, under the config category.
- Rows flagged `diag` are diagnostic entities, disabled by default. This includes unknown registers.

kermid republishes discovery when HA sends `online` on `homeassistant/status`.

Writes from HA only work when kermid runs with `--allow-write`.

D275 example: the airflow the vendor app shows is the mean of the two fan flows. You can rebuild it
as a template sensor (entity ids depend on your device and entity names):

```yaml
template:
  - sensor:
      - name: "Ventilation airflow"
        unit_of_measurement: "m³/h"
        state: >
          {{ ((states('sensor.kermi_d275_ventilation_unit_fan_supply')|float * states('number.kermi_d275_ventilation_unit_high_supply')|float
             + states('sensor.kermi_d275_ventilation_unit_fan_exhaust')|float * states('number.kermi_d275_ventilation_unit_high_exhaust')|float) / 200) | round(1) }}
```

## Command port

```
$ kermid find -c vmd temp
vmd temp_extract = 19.96 °C
vmd temp_outdoor = 9.73 °C
...
$ kermid read -f -c vmd temp_outdoor
9.73
$ kermid write -c vmd low_exhaust 30          # needs --allow-write
30
$ kermid find -v -c vmd chimney
vmd chimney_mode = off  [unit 2 addr 41023 onoff r poll 10s read 3s ago] Chimney (fireplace) mode active
```

The protocol is line based: send a command, and the response ends with an empty line. `nc localhost 8888` works.

## Adding a product

1. Run `kermid identify` to see the product id and name of the unknown node.
2. Run `kermid scan --unit N --from 41000 --to 42999 --out scan.csv` to list readable registers.
   With the daemon running, this goes through it automatically.
3. Change one thing at a time in the vendor app, `kermid identify --dump` before/after, diff.
4. Write `<vendor>/<node>.csv` (see [docs/CONFIG.md](docs/CONFIG.md)) and add a line to
   `products.csv`. Then run `kermid check`.
5. Please [contribute the file](../CONTRIBUTING.md), and remove identifiers from scans first. Mark rows you couldn't confirm in the comment column, and keep unknown
   registers as `diag` rows: they help the next person.

## Safety

- Writes are off by default. Turn them on with `--allow-write`, and preferably narrow them with `--write-allow`.
- Every writable numeric row must have `min` and `max`. Writes outside that range are rejected.
- Every write is logged at WARN level with the old and new value, and read back.
- Unknown registers are never written by kermid. `raw` and the pass-through only send writes
  when you explicitly enable them.

## Building

```bash
make            # test + build bin/kermid
make cross      # static binaries for all targets into dist/
make docker     # container image
make check      # validate configs/
```

## For Agents

- All device knowledge belongs in `configs/` (CSV). Code must stay product-agnostic: no model-specific branches in Go.
- New or changed rows: run `kermid check`, add a test vector in `internal/config/config_test.go` when the
  decoding is new, and mark unconfirmed rows in the comment column and in `#@ status=`.
- Writes to real hardware need explicit human approval, every time. Prefer the simulator (`internal/sim`) for tests.
  Through a running daemon, use `kermid ctl "raw …"` and never open the serial port a second time.
- Rows that expose credentials or identifiers get `hass=secret`. They are never published to MQTT.
- Keep `README.md` (options, topics) and `docs/CONFIG.md` (formats) in sync with code changes.
- Build and test with the local toolchain: `GOTOOLCHAIN=local go test ./...`, then `make check`.

## License and credits

Register layouts for the untested products come from pyairios by Samuel Cabrero (Apache-2.0).
The Kermi (Vasco) D275 map was reverse engineered against the vendor app.
kermid is not affiliated with Airios, Kermi, Vasco, Siber or ClimaRad.
kermid is MIT licensed; see [LICENSE](LICENSE) and [THIRD_PARTY.md](THIRD_PARTY.md).
