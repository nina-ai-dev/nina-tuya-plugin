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

**How it runs.** Inside Nina's own process, as a WASM module (`plugin.yaml` `module:`; its release carries
`nina-tuya.wasm`, the same file for every machine; nina-live `app/modules.go` and `wasmplug`). Nina hands it her
calls (its MCP tool, its card's `/ui/*`) and ticks it every second, in which its loop runs; its HTTP (Tuya's cloud,
her `/api/do`) goes through her. `cmd/nina-tuya/wasm.go` is that edge; `proc.go` still builds it as a process, for
working on it alone. Its settings are its data folder's `tuya.json` (chmod 600). Every five minutes each sensor's
reading goes into her world ("sensor office: 21.4 °C, 48 % humidity, battery high (12 min ago)") and to its card;
her tasks get `tuya_sensors`.