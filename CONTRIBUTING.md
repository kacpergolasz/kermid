# Adding a Kermi (Vasco) device

Register files for other Kermi (Vasco) units, gateways and remotes are welcome, also partial ones.
A device is described by a CSV file. No programming is needed.

The commands below are for the Docker setup, run in `kermid/contrib/docker`.
With a systemd install, drop `docker compose exec kermid /` and the `--device` option.

## Rules first

- **Only read while exploring.** Never write to a register whose meaning you do not know:
  it can change frost protection, heater or bypass behaviour.
- **Redact before you share** (see below).

## 1. Identify the device

```bash
docker compose exec kermid /kermid identify --device ctl:127.0.0.1:8888
```

Note the product id, product name and unit number.

## 2. Sweep its registers

```bash
docker compose exec kermid /kermid scan --unit 2 --from 41000 --to 42999 --device ctl:127.0.0.1:8888
```

## 3. Find out what each register means

Change **one** thing in the vendor app, scan again and compare. Temperatures and fan levels can
be matched by comparing with what the app shows at the same moment.

## 4. Write the files

1. Add `kermid/configs/<vendor>/<node>.csv`. The format is in [kermid/docs/CONFIG.md](kermid/docs/CONFIG.md), and
   [the D275 file](kermid/configs/vasco/vmd-17rps01.csv) is a full example.
2. Add one line to `kermid/configs/products.csv`.
3. Set `#@ status=untested` unless you confirmed it on your own device. Mark unsure rows in the
   comment column, and keep unknown registers as `diag` rows.
4. Every writable number needs `min` and `max`, taken from the vendor app.
5. Run the check: `cd kermid && make check` (needs Go), or
   `docker compose run --rm --build kermid check`.

## 5. Open a pull request

Say which device and software version you have, how you confirmed the values, and whether you
tested any writes. If you copy register layouts from another project, name it and its license.

## Redaction list

Remove these rows from scan files and keep the values out of issues, pull requests and logs:

| Unit | Registers | Contains |
|---|---|---|
| all | 40000-40001 | RF address (serial number) |
| gateway | 41001-41008 | network addresses |
| gateway | 41012-41014, 41091-41093 | WiFi MAC address |
| gateway | 41034-41071, 41094-41098 | cloud address with your device's secret ID |

Also check screenshots and logs for serial numbers, IP addresses and WiFi names.
