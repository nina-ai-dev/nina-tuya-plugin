#!/usr/bin/env python3
"""Home Assistant's Tuya tables as the plugin's data (tuya/devices.tsv).

Home Assistant's Tuya integration (home-assistant/core, homeassistant/components/tuya, Apache-2.0) knows, for each
Tuya device category, which data points are a light, a switch, a sensor or a binary sensor. Those tables are read
here from its Python source (its syntax tree, never run) and written as plain data: per category, each entity's
kind, its data point codes (several: the first the device has), and for sensors their class and unit.
Configuration and diagnostic entities (backlights, indicators, signal strength) are left out, batteries kept.

    python3 tools/ha_tables.py DIR_WITH_HA_TUYA_FILES REVISION > tuya/devices.tsv

One line per entity, tab-separated: category, kind, codes (comma-separated: the first the device has), name,
brightness codes, colour temperature codes, class, unit, on values (comma-separated). Lines starting # are notes.

DIR holds const.py, light.py, switch.py, sensor.py and binary_sensor.py of one Home Assistant revision.
"""
import ast
import json
import sys

src, rev = sys.argv[1], sys.argv[2]


def enum_values(tree, cls):
    out = {}
    for node in tree.body:
        if isinstance(node, ast.ClassDef) and node.name == cls:
            for st in node.body:
                if isinstance(st, ast.Assign) and isinstance(st.value, ast.Constant):
                    out[st.targets[0].id] = st.value.value
    return out


const = ast.parse(open(f"{src}/const.py").read())
DP = enum_values(const, "DPCode")
CAT = enum_values(const, "DeviceCategory")


class Ev:
    def __init__(self, tree):
        self.names = {}
        for node in tree.body:
            t = None
            if isinstance(node, ast.Assign) and isinstance(node.targets[0], ast.Name):
                t, v = node.targets[0].id, node.value
            elif isinstance(node, ast.AnnAssign) and isinstance(node.target, ast.Name) and node.value is not None:
                t, v = node.target.id, node.value
            if t:
                self.names[t] = v

    def ev(self, n):
        if isinstance(n, ast.Constant):
            return n.value
        if isinstance(n, ast.Attribute):
            base = n.value.id if isinstance(n.value, ast.Name) else ast.unparse(n.value)
            if base == "DPCode":
                return DP.get(n.attr, n.attr.lower())
            if base == "DeviceCategory":
                return CAT.get(n.attr, n.attr.lower())
            return f"{base}.{n.attr}"
        if isinstance(n, (ast.Tuple, ast.List)):
            out = []
            for e in n.elts:
                if isinstance(e, ast.Starred):
                    out.extend(self.ev(e.value))
                else:
                    out.append(self.ev(e))
            return out
        if isinstance(n, ast.Name):
            if n.id in self.names:
                return self.ev(self.names[n.id])
            return n.id
        if isinstance(n, ast.Dict):
            return {self.ev(k): self.ev(v) for k, v in zip(n.keys, n.values)}
        if isinstance(n, ast.Call):
            d = {"_": ast.unparse(n.func)}
            for kw in n.keywords:
                if kw.arg:
                    d[kw.arg] = self.ev(kw.value)
            return d
        return ast.unparse(n)


def codes(v):
    if v is None:
        return []
    return [v] if isinstance(v, str) else [c for c in v if isinstance(c, str)]


UNITS = {"UnitOfTemperature.CELSIUS": "°C", "PERCENTAGE": "%", "UnitOfPower.WATT": "W", "UnitOfEnergy.KILO_WATT_HOUR": "kWh",
         "UnitOfElectricCurrent.MILLIAMPERE": "mA", "UnitOfElectricPotential.VOLT": "V", "UnitOfPressure.HPA": "hPa",
         "CONCENTRATION_PARTS_PER_MILLION": "ppm", "CONCENTRATION_MICROGRAMS_PER_CUBIC_METER": "µg/m³",
         "LIGHT_LUX": "lx", "UnitOfTime.SECONDS": "s", "UnitOfTime.MINUTES": "min"}


def table(file, var, kind):
    tree = ast.parse(open(f"{src}/{file}").read())
    e = Ev(tree)
    out = {}
    for cat, descs in e.ev(e.names[var]).items():
        ents = []
        for d in descs:
            if not isinstance(d, dict):
                continue
            ec = str(d.get("entity_category", ""))
            battery = "BATTERY" in str(d.get("device_class", "")) or any(c.startswith("battery") for c in codes(d.get("key")))
            if "CONFIG" in ec or ("DIAGNOSTIC" in ec and not battery):  # a battery is kept: whether to change it
                continue
            x = {"kind": kind, "codes": codes(d.get("key"))}
            if kind == "light":
                for k in ("brightness", "color_temp", "color_data", "color_mode"):
                    if codes(d.get(k)):
                        x[k] = codes(d.get(k))
            if kind in ("sensor", "binary_sensor"):
                dc = str(d.get("device_class", ""))
                if dc:
                    x["class"] = dc.split(".")[-1].lower()
                u = d.get("native_unit_of_measurement")
                if u:
                    x["unit"] = UNITS.get(str(u), str(u))
                if kind == "binary_sensor":
                    on = d.get("on_value")
                    if on is not None:
                        x["on"] = on if isinstance(on, list) else [on]
            name = d.get("translation_key") or d.get("name")
            if isinstance(name, str):
                x["name"] = name
            if x["codes"]:
                ents.append(x)
        if ents:
            out.setdefault(cat, []).extend(ents)
    return out


cats = {}
for file, var, kind in (("light.py", "LIGHTS", "light"), ("switch.py", "SWITCHES", "switch"),
                        ("sensor.py", "SENSORS", "sensor"), ("binary_sensor.py", "BINARY_SENSORS", "binary_sensor")):
    for cat, ents in table(file, var, kind).items():
        cats.setdefault(cat, []).extend(ents)
print(f"# Home Assistant's Tuya integration (home-assistant/core {rev}, homeassistant/components/tuya, Apache-2.0):")
print("# its tables as data (Apache-2.0: NOTICE, LICENSES/Apache-2.0.txt), by tools/ha_tables.py. category kind codes name brightness color_temp class unit on")
for cat in sorted(cats):
    for x in cats[cat]:
        j = lambda k: ",".join(x.get(k, []))
        print("\t".join([cat, x["kind"], j("codes"), x.get("name", ""), j("brightness"), j("color_temp"),
                         x.get("class", ""), x.get("unit", ""), ",".join(str(v) for v in x.get("on", []))]))
