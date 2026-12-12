# nina-tuya-plugin

Nina's Tuya sensors: temperature, humidity and battery of the person's Tuya devices (a TH01Y Wi-Fi sensor, and the
like), read from Tuya's cloud through the person's own Tuya IoT cloud project.

**Why the cloud.** A battery Wi-Fi sensor on its stock firmware sleeps and wakes only to send its reading to Tuya's
cloud. On pero (2026-12-03) three LAN captures, with its button pressed and after a re-pairing, held nothing from it:
no Tuya announcement, not even a broadcast. The cloud keeps its last reading, which is what Nina shows.

**Setup, once.** In Nina's settings (Tuya sensors): your Smart Life user code (the app: Me → ⚙ → Account and Security
→ User Code), then the QR code her card shows, scanned in Smart Life and confirmed. That is Tuya's Device Sharing, the
way Home Assistant's Tuya integration signs in, with Home Assistant's app identity: your own account, no Tuya developer
project. Then the sensors, from your account's devices or by device ID (the sensor → ✎ → Device information →
Virtual ID). The client is a Go port of Tuya's MIT-licensed tuya-device-sharing-sdk (its crypto checked against it).

**Its devices.** Every device of the account, discovered by Home Assistant's Tuya tables (`tuya/devices.tsv`, made
from its integration by `tools/ha_tables.py`; NOTICE): per device category, which data points are a light, a switch,
a sensor or a binary sensor; the device's own specifications give their types, scales and units. A category the
tables do not know is read by its data points alone. Each device is a line in her world ("light bedroom
(LED_Geiling lights): on, 40 %"; "sensor kitchen (T & H Sensor 1): 24.6 °C, 43 % humidity, battery high"); her
tasks get `tuya_devices` and `tuya_control` (on, off, brightness: Tuya's commands, signed and sealed as its SDK
sends them); its card lists them with on and off.

**Her home.** It is one of her home's providers (`home: true`; nina-live `app/homes.go`), beside Home Assistant or
alone: a device the person gives a room on its card (one of her home's rooms, which she tells it through the `home`
facility, or a new one) joins her home's map at her next start, a light and a thermometer as her rules know them;
her rules' commands to its lights come back to it (`nina_home_do`), and its states go to her world (`home_event`) as
`light.tuya_ID`, `sensor.tuya_ID_temperature` and `sensor.tuya_ID_humidity`, each when it changes and at least every
half hour. It needs a Nina with the `home` facility (nina-live 79c0bd7 or later).

**How it runs.** Inside Nina's own process, as a WASM module on her plugin contract (nina-live `wasmplug/ABI.md`):
her HTTP (with TLS), JSON, crypto, QR codes and its settings are hers, so the module carries only its own code —
216 KB built with TinyGo, and ~21 MB of her memory in a Nina-sized process (it was 11.7 MB and ~110 MB with Go's
net/http, TLS and JSON inside; 2.4 MB and ~38 MB with Go on her contract). Its release builds it with TinyGo 0.45
(`tinygo build -target=wasip1 -buildmode=c-shared -no-debug -opt=z -o nina-tuya.wasm ./cmd/nina-tuya`); Go builds it
too (`GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared`), and its CI checks both. No goroutines: her ticks drive it (a sign-in asked about every two seconds, the readings every five
minutes). `plugin/` is the plugin, `tuya/` Tuya's protocol, `cmd/nina-tuya` the module's edge (her imports, its
exports); tests run natively on `internal/native`, Nina's facilities in Go. Its settings are kept by Nina (mode 600).
Every five minutes each sensor's reading goes into her world ("sensor office: 21.4 °C, 48 % humidity, battery high
(12 min ago)") and to its card; her tasks get `tuya_sensors`.
## Its own self-check

It tells Nina the state of its link to Tuya's cloud (`tell("plugin_health")`, nina-live `wasmplug/ABI.md` and
`docs/design/plugin-health.md`), when it changes and once after its start:

| link | when | what the person can do |
|---|---|---|
| `well` | Tuya answered a request of the signed-in account | |
| `unset` | there is no sign-in: never one, or the person signed out on its card. Nothing failed: the person is told nothing, its devices are away, its card says "not set up yet" | sign in on her Settings, Tuya (the Smart Life user code and its QR code) |
| `unsigned` | Tuya refuses the sign-in there is: its token, its signature, its renewal | sign in again on her Settings, Tuya |
| `unreachable` | Tuya's cloud gave no answer twice in a row (the network, or a 5xx); the second reading is asked twenty seconds after the first, so one dropped connection is not said | check her internet connection; she asks again by herself |

An access token Tuya ends before its time is renewed once and the request asked again: only a renewal Tuya refuses
is `unsigned`. Its words (`why`, `fix`) never carry a token or a request's URL (a renewal's URL has the refresh
token: `tuya.NoURL`). Her world then puts its devices down with the reason, her rules get `plugin(tuya, K)`, and the
person is told once each way (of `unset`, nothing). A Nina from before the value `unset` (she refuses it) is told
nothing of a plugin not set up, asked once, and never `unsigned` in its place. Tests: `plugin/health_test.go`,
against a fake cloud with made-up tokens.
