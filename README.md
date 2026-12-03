# nina-tuya-plugin

Nina's Tuya sensors: temperature, humidity and battery of the person's Tuya devices (a TH01Y Wi-Fi sensor, and the
like), read from Tuya's cloud through the person's own Tuya IoT cloud project.

**Why the cloud.** A battery Wi-Fi sensor on its stock firmware sleeps and wakes only to send its reading to Tuya's
cloud. On pero (2026-12-03) three LAN captures, with its button pressed and after a re-pairing, held nothing from it:
no Tuya announcement, not even a broadcast. The cloud keeps its last reading, which is what Nina shows.

**Setup, once.** At [iot.tuya.com](https://iot.tuya.com): a Cloud project (Smart Home, the data center of your Smart
Life account: Central Europe for Romania), your Smart Life account linked to it (Devices → Link App Account, the QR
in Smart Life), then the project's Access ID and Access Secret in Nina's settings (Tuya sensors). Then each sensor by
its device ID: in Smart Life, the sensor → ✎ → Device information → Virtual ID.

**How it runs.** `nina-tuya` is its own process: Nina starts it from her plugin store (`plugin.yaml` `process:`; its
release carries `nina-tuya-linux-{amd64,arm64}`). Its settings are its data folder's `tuya.json` (chmod 600). Every
five minutes each sensor's reading goes into her world ("sensor office: 21.4 °C, 48 % humidity, battery high (12 min
ago)") and to its card; her tasks get `tuya_sensors`.
