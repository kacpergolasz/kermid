# kermid: local control for Kermi (Vasco) D275 ventilation

> **Unofficial application.** kermid is a community project. It is not made, endorsed or supported
> by Kermi, Vasco or Airios. Parts of the register map were worked out by experiment and may be wrong.
> You use it at your own risk, and it may affect your warranty.

kermid reads your ventilation unit over a USB cable and shows it in
[Home Assistant](https://www.home-assistant.io/). No cloud is needed, and the vendor app keeps working.

**Tested with:** the Kermi (Vasco) D275 heat recovery ventilation unit and its Airios BRDG-02EM23
RF gateway. Register files for some other Airios-based products are included but **untested**
(see the [device list](kermid/README.md#supported-devices)).

```
 Kermi D275 ))) radio ))) gateway ──USB cable──► your computer: kermid ─► MQTT ─► Home Assistant
```

## Words used here

- **Gateway** (or bridge): the small box that came with the unit for the phone app. It talks to the unit by radio.
- **MQTT**: a simple way for programs to pass messages. A **broker** is the program in the middle. We use Mosquitto.
- **Home Assistant**: free smart home software with a web page showing your devices.
- **kermid**: this program. It asks the gateway for values and sends them to the broker.
  The idea comes from [ebusd](https://github.com/john30/ebusd), which does this for heating systems.
  You do not need ebusd.

## What you can see and do

- Air temperatures (outdoor, extract, supply, exhaust), fan speeds, current mode, timer, chimney mode.
- With control switched on: change the mode, start timers and chimney mode, change settings.
- Not available: bypass control, and bypass or pre-heater status.

## What you need

- The D275 with its Airios gateway, already working with the vendor app.
- An always-on Linux computer near the gateway, such as a Raspberry Pi 3, 4 or 5 with a 64-bit
  Raspberry Pi OS. Windows and macOS will not work with these steps, because Docker there cannot use the USB port.
- A USB data cable from the gateway to that computer. The cable also powers the gateway.

## Setup

### 1. Plug in the gateway

Connect it to the computer with the USB cable, open a terminal on that computer and run:

```bash
ls /dev/serial/by-id/
```

You should see a name such as `usb-Honeywell_Modbus_XXXXXXXXX-if00`. Note it down.
If nothing appears, try another cable: many cables only carry power.

### 2. Install Docker and get kermid

```bash
sudo apt update && sudo apt install -y git curl
curl -fsSL https://get.docker.com | sudo sh
sudo usermod -aG docker $USER      # then log out and in again
git clone https://github.com/kacpergolasz/kermid.git
cd kermid/kermid/contrib/docker
```

### 3. Write your settings

```bash
cp .env.example .env
nano .env
```

Set `KERMID_USB` to `/dev/serial/by-id/` followed by the name from step 1, and `TZ` to your time zone.
If you have nothing else installed, leave the rest as it is.

### 4. Start

```bash
docker compose up -d
docker compose exec kermid /kermid info
```

This downloads the published image. `info` should list two nodes: the gateway (`BRDG-02EM23`)
and the ventilation unit (`VMD-17RPS01`). After the gateway restarts, values can stay empty for
about 10 minutes, until the unit reports by radio.

### 5. Set up Home Assistant

1. In a browser on your network, open `http://<computer's IP address>:8123`
   (`hostname -I` shows the address). Create your account.
2. Go to **Settings → Devices & services → Add integration**, choose **MQTT**.
3. Enter broker `127.0.0.1`, port `1883`, and leave user and password empty.
4. Open the MQTT integration. The D275 and its gateway are listed as devices, with all their values.

### Already have Home Assistant?

kermid only needs to reach the same MQTT broker as your Home Assistant. In `.env`, set
`COMPOSE_PROFILES=` (empty) and fill in `MQTT_HOST`, `MQTT_USER` and `MQTT_PASSWORD`, then
do step 4. The MQTT integration in Home Assistant must already be set up. With Home Assistant OS,
install the **Mosquitto broker** add-on and use the Home Assistant machine's address as `MQTT_HOST`.

## Switching on control

kermid starts **read only**. To allow changes from Home Assistant, set `ALLOW_WRITE=true` in `.env`
and run `docker compose up -d`. Changes go to a real ventilation unit, including frost protection
settings, so check the values before you change them.

## Troubleshooting

Start with `docker compose logs kermid`.

| Problem | Try |
|---|---|
| `set KERMID_USB in .env` | Do step 3 in the folder with `docker-compose.yml` |
| `no such file or directory` for the device | The name in `KERMID_USB` does not match step 1 |
| Device is busy, or garbled answers | Another program uses the USB port. Only one may |
| No devices in Home Assistant | Check the MQTT integration and the kermid log for MQTT errors |
| All values empty | Wait 10 minutes. Check that the vendor app can still reach the unit |

To update: `git pull`, then `docker compose pull && docker compose up -d`.

## More

- [Daemon reference](kermid/README.md): other install methods (systemd), options, MQTT topics, WiFi connection.
- [Register map](REGISTERS.md) for the D275, including the [open questions](REGISTERS.md#open-questions).
- [Contributing another Kermi device](CONTRIBUTING.md).

## For AI agents

If you are helping someone set this up or changing the code:

- **Ask before every write to real hardware**, including `ALLOW_WRITE=true`, `kermid write`, `kermid raw`
  and publishing to a `/set` topic. Name the register, the value and how to undo it.
- Never open the serial port while kermid runs. Inside Docker, send `identify` and `scan` through the daemon:
  `docker compose exec kermid /kermid identify --dump --device ctl:127.0.0.1:8888`.
- Registers 41034-41071 and 41091-41098 on the gateway identify the owner's device and cloud account.
  Do not print them into chat, issues or commits. See the redaction list in [CONTRIBUTING.md](CONTRIBUTING.md).
- Do not publish port 8888 or enable the Modbus pass-through on an untrusted network: neither has a password.
- Device knowledge belongs in `kermid/configs/` (CSV), not in Go code. Change `REGISTERS.md` together with the D275 CSV.
- Checks: `cd kermid && go vet ./... && go test ./... && make check`. The tests use a simulator, no hardware.

## License

[MIT](LICENSE). Some register files come from [pyairios](https://github.com/scabrero/pyairios) and are
Apache-2.0, see [THIRD_PARTY.md](THIRD_PARTY.md). Kermi, Vasco and Airios are trademarks of their owners.
