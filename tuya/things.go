package tuya

// The account's devices in general (the user, 2026-12-05: "minimal discovery on sensors and actuators … port their
// code"): Home Assistant's Tuya tables (devices.tsv, made by tools/ha_tables.py from its integration, Apache-2.0)
// say, per device category, which data points are a light, a switch, a sensor or a binary sensor; a device's own
// specifications say each data point's type and scale. A Thing is a device with the entities it has; its state is its
// data points as Tuya's cloud last heard them; a command sets data points (POST /v1.1/m/thing/{id}/commands, as
// Tuya's device sharing SDK sends it).

import (
	_ "embed"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
)

//go:embed devices.tsv
var tables string

// Entity is one of a device's lights, switches, sensors or binary sensors.
type Entity struct {
	Kind   string   // light | switch | sensor | binary_sensor
	Code   string   // its data point
	Name   string   // Home Assistant's key for it ("temperature", "battery_state", "indexed_light"); "" the device itself
	Bright string   // a light's brightness data point
	Temp   string   // a light's colour temperature data point
	Colour string   // a light's colour data point (hue, saturation, value: a JSON document)
	Mode   string   // a light's work mode data point (white | colour …)
	Class  string   // a sensor's class (temperature, humidity, battery, gas…)
	Unit   string   // its unit
	On     []string // a binary sensor's values that mean on
}

// Spec is a data point's type and range (its device's specifications).
type Spec struct {
	Type                  string // Boolean | Integer | Enum | String | Json…
	Unit                  string // its unit ("℃" said °C)
	Scale, Min, Max, Step int
	Range                 []string
	HSV                   [3]int // a colour data point's maxima: hue, saturation, value (0: none given)
}

// Thing is one of the account's devices: its entities and its data points now.
type Thing struct {
	ID, Name, Category string
	Online             bool
	Entities           []Entity
	Status             map[string]string // code → value (a string unquoted, else its JSON: true, 214)
	Specs              map[string]Spec
}

// Kinds is what it is, in words: "light", "sensor", "switch and sensor".
func (t Thing) Kinds() string {
	var ks []string
	for _, e := range t.Entities {
		k := strings.ReplaceAll(e.Kind, "binary_sensor", "sensor")
		if !contains(ks, k) {
			ks = append(ks, k)
		}
	}
	return strings.Join(ks, " and ")
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// row is one of the table's entities: its candidate codes (the first the device has is its own).
type row struct {
	e                   Entity
	codes, bright, temp []string
}

var table map[string][]row // category → its entities (read once)

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func loadTable() {
	table = map[string][]row{}
	for _, l := range strings.Split(tables, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 9 || strings.HasPrefix(l, "#") {
			continue
		}
		table[f[0]] = append(table[f[0]], row{e: Entity{Kind: f[1], Name: f[3], Class: f[6], Unit: f[7], On: split(f[8])},
			codes: split(f[2]), bright: split(f[4]), temp: split(f[5])})
	}
}

// entities: the table's entities for a category whose data points the device has (the first of each one's codes).
// A category the table does not know (or none) is read by its data points alone: each entity of any category whose
// code the device has (the first found for a code).
func entities(category string, has func(string) bool) []Entity {
	if table == nil {
		loadTable()
	}
	rows, known := table[category]
	if !known {
		for _, rs := range table {
			rows = append(rows, rs...)
		}
	}
	first := func(cs []string) string {
		for _, c := range cs {
			if has(c) {
				return c
			}
		}
		return ""
	}
	var out []Entity
	seen := map[string]bool{}
	for _, r := range rows {
		code := first(r.codes)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		e := r.e
		e.Code, e.Bright, e.Temp = code, first(r.bright), first(r.temp)
		if e.Kind == "light" && e.Name == "" { // the device's own light: its colour by Tuya's standard data points
			e.Colour, e.Mode = first(colourCodes), first(modeCodes)
		}
		out = append(out, e)
	}
	return out
}

// specsOf: a device's data points' types and ranges (kept: they do not change).
func (c *Client) specsOf(id string) map[string]Spec {
	if s, ok := c.specs[id]; ok {
		return s
	}
	r, _, err := c.request("GET", "/v1.1/m/life/"+Escape(id)+"/specifications", nil, false)
	if err != nil {
		return nil
	}
	out := map[string]Spec{}
	for _, list := range []string{"functions", "status"} {
		for i, n := 0, Count(c.H, r, list); i < n; i++ {
			at := list + "." + strconv.Itoa(i) + "."
			code := Str(c.H, r, at+"code")
			if _, seen := out[code]; seen || code == "" {
				continue
			}
			vals := []byte(Str(c.H, r, at+"values")) // a JSON document in a string
			s := Spec{Type: Str(c.H, r, at+"type"), Unit: strings.ReplaceAll(Str(c.H, vals, "unit"), "℃", "°C")}
			s.Scale, s.Min, s.Max, s.Step = int(Int(c.H, vals, "scale")), int(Int(c.H, vals, "min")), int(Int(c.H, vals, "max")), int(Int(c.H, vals, "step"))
			for k, part := range []string{"h", "s", "v"} {
				s.HSV[k] = int(Int(c.H, vals, part+".max"))
			}
			for j, m := 0, Count(c.H, vals, "range"); j < m; j++ {
				s.Range = append(s.Range, Str(c.H, vals, "range."+strconv.Itoa(j)))
			}
			out[code] = s
		}
	}
	if c.specs == nil {
		c.specs = map[string]map[string]Spec{}
	}
	c.specs[id] = out
	return out
}

// Things are devices now (their IDs; at most 20 a request, as Tuya takes them).
func (c *Client) Things(ids []string) ([]Thing, error) {
	var out []Thing
	for len(ids) > 0 {
		n := min(len(ids), 20)
		ds, _, err := c.request("GET", "/v1.0/m/life/ha/devices/detail", []string{"devIds", strings.Join(ids[:n], ",")}, false)
		if err != nil {
			return out, err
		}
		ids = ids[n:]
		for i, m := 0, Count(c.H, ds, ""); i < m; i++ {
			at := strconv.Itoa(i) + "."
			t := Thing{ID: Str(c.H, ds, at+"id"), Name: Str(c.H, ds, at+"name"), Category: Str(c.H, ds, at+"category"),
				Online: Str(c.H, ds, at+"online") == "true", Status: map[string]string{}}
			for j, k := 0, Count(c.H, ds, at+"status"); j < k; j++ {
				s := at + "status." + strconv.Itoa(j) + "."
				t.Status[Str(c.H, ds, s+"code")] = Str(c.H, ds, s+"value")
			}
			t.Specs = c.specsOf(t.ID)
			t.Entities = entities(t.Category, func(code string) bool {
				_, st := t.Status[code]
				_, sp := t.Specs[code]
				return st || sp
			})
			t.Entities = append(t.Entities, gauges(t)...)
			out = append(out, t)
		}
	}
	return out, nil
}

// celsius: a data point's unit that makes it a thermometer (specsOf writes Tuya's ℃ so)
const celsius = "°C"

// gauges: a device's thermometers by its own specifications, whatever its category: a data point it reports whose unit
// is °C and that no entity of Home Assistant's table already reads (a gas sensor's thermometer, the user, 2026-12-18:
// "it also has the thermometer, which we don't see"; the table gives a gas sensor only its gas and battery).
func gauges(t Thing) []Entity {
	have := map[string]bool{}
	for _, e := range t.Entities {
		have[e.Code], have[e.Bright], have[e.Temp] = true, true, true
	}
	var codes []string
	for code, sp := range t.Specs {
		if _, reported := t.Status[code]; reported && sp.Unit == celsius && !have[code] {
			codes = append(codes, code)
		}
	}
	sort.Strings(codes) // one order, whatever the map's
	var out []Entity
	for _, code := range codes {
		out = append(out, Entity{Kind: "sensor", Code: code, Name: "temperature", Class: "temperature", Unit: celsius})
	}
	return out
}

// Number is a data point's value scaled by its specifications (tenths of a degree: 214 → 21.4).
func (t Thing) Number(code string) (float64, bool) {
	f, err := strconv.ParseFloat(t.Status[code], 64)
	if err != nil {
		return 0, false
	}
	scale := t.Specs[code].Scale
	if _, known := t.Specs[code]; !known && strings.Contains(code, "temp") && math.Abs(f) > 100 { // tenths, as these send
		scale = 1
	}
	return f / math.Pow(10, float64(scale)), true
}

// IsOn: a light or switch is on; a binary sensor reads one of its on values.
func (t Thing) IsOn(e Entity) bool {
	v := t.Status[e.Code]
	if e.Kind == "binary_sensor" && len(e.On) > 0 {
		return contains(e.On, v)
	}
	return v == "true"
}

// Brightness is a light's brightness in percent of its range (false: none).
func (t Thing) Brightness(e Entity) (int, bool) {
	if e.Colour != "" && (e.Bright == "" || t.Status[e.Mode] == modeColour) { // in colour: the colour's own value, as it
		// is set (brightnessCommand); its white's brightness is not what shows (the bedroom light read "35 %" in colour)
		if _, _, v, ok := t.colourNow(e); ok {
			return int(math.Round(v)), true
		}
	}
	if e.Bright == "" {
		return 0, false
	}
	v, err := strconv.Atoi(t.Status[e.Bright])
	if err != nil {
		return 0, false
	}
	s := t.Specs[e.Bright]
	if s.Max <= s.Min {
		s.Min, s.Max = 10, 1000 // Tuya's usual range when it has none
	}
	return int(math.Round(float64(v-s.Min) * 100 / float64(s.Max-s.Min))), true
}

// Say is an entity's state in words: "on, 40 %", "21.4 °C", "48 % humidity", "battery high", "gas: clear".
func (t Thing) Say(e Entity) string {
	switch e.Kind {
	case "light", "switch":
		s := "off"
		if t.IsOn(e) {
			s = "on"
			if b, ok := t.Brightness(e); ok {
				s += ", " + strconv.Itoa(b) + " %"
			}
		}
		if e.Name != "" && e.Name != "switch" && e.Name != "plug" {
			s = strings.ReplaceAll(e.Name, "_", " ") + " " + s
		}
		return s
	case "binary_sensor":
		what := firstOf(e.Class, strings.ReplaceAll(e.Name, "_", " "), e.Code)
		if t.IsOn(e) {
			return what + ": detected"
		}
		return what + ": clear"
	}
	v := t.Status[e.Code]
	if f, ok := t.Number(e.Code); ok {
		v = strconv.FormatFloat(f, 'f', -1, 64)
		unit := firstOf(t.Specs[e.Code].Unit, e.Unit)
		if unit == "" && e.Class == "temperature" {
			unit = "°C"
		}
		if unit == "" && (e.Class == "humidity" || e.Code == "battery_percentage") {
			unit = "%"
		}
		if unit != "" {
			v += " " + unit
		}
	}
	switch {
	case e.Class == "temperature":
		return v
	case e.Class == "humidity":
		return v + " humidity"
	case e.Class == "battery" || strings.HasPrefix(e.Code, "battery"):
		return "battery " + v
	}
	return firstOf(strings.ReplaceAll(e.Name, "_", " "), e.Code) + " " + v
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// State is the device in words: "on, 40 %"; "21.4 °C, 48 % humidity, battery high"; "offline".
func (t Thing) State() string {
	if !t.Online {
		return "offline (Tuya's cloud does not reach it)"
	}
	var parts []string
	for _, e := range t.Entities {
		if _, has := t.Status[e.Code]; has {
			parts = append(parts, t.Say(e))
		}
	}
	if len(parts) == 0 {
		return "nothing read"
	}
	return strings.Join(parts, ", ")
}

// alarms: the binary sensors' classes that warn (a gas leak, smoke, water): "OK" when none is detected.
var alarms = map[string]bool{"gas": true, "smoke": true, "carbon_monoxide": true, "moisture": true, "safety": true, "problem": true, "tamper": true}

// Brief is the device in a few words for her Home card: "on, 72 %" or "off" for a light or switch; "OK" or "gas
// detected" for a sensor that warns; "24.6 °C, 43 %" for one that reads the air; "offline". alarm: something detected.
func (t Thing) Brief() (brief string, alarm bool) {
	if !t.Online {
		return "offline", false
	}
	var air, warn []string
	warns := false
	for _, e := range t.Entities {
		if _, has := t.Status[e.Code]; !has {
			continue
		}
		switch {
		case e.Kind == "light" || e.Kind == "switch":
			s := "off"
			if t.IsOn(e) {
				s = "on"
				if b, ok := t.Brightness(e); ok {
					s += ", " + strconv.Itoa(b) + " %"
				}
			}
			return s, false
		case e.Kind == "binary_sensor" && alarms[e.Class]:
			warns = true
			if t.IsOn(e) && !contains(warn, e.Class) {
				warn = append(warn, strings.ReplaceAll(e.Class, "_", " "))
			}
		case e.Kind == "sensor" && (e.Class == "temperature" || e.Class == "humidity"):
			if f, ok := t.Number(e.Code); ok {
				if e.Class == "temperature" {
					air = append(air, strconv.FormatFloat(f, 'f', 1, 64)+" °C")
				} else {
					air = append(air, strconv.FormatFloat(f, 'f', 0, 64)+" %")
				}
			}
		}
	}
	switch {
	case len(warn) > 0:
		return strings.Join(warn, ", ") + " detected", true
	case warns:
		return "OK", false
	case len(air) > 0:
		return strings.Join(air, ", "), false
	}
	return t.State(), false
}

// Reading is the temperature, humidity and battery among its entities (the card's sensor reading).
func (t Thing) Reading() Reading {
	r := Reading{ID: t.ID, Name: t.Name, Online: t.Online, Category: t.Category}
	for _, e := range t.Entities {
		f, ok := t.Number(e.Code)
		switch {
		case e.Kind != "sensor":
		case e.Class == "temperature" && ok && r.Temperature == nil:
			r.Temperature = &f
		case e.Class == "humidity" && ok && r.Humidity == nil:
			r.Humidity = &f
		case strings.HasPrefix(e.Code, "battery_state"):
			r.Battery = t.Status[e.Code]
		case strings.HasPrefix(e.Code, "battery") && ok && r.Battery == "":
			r.Battery = strconv.FormatFloat(f, 'f', 0, 64) + " %"
		}
	}
	return r
}

// Command sets data points: code, its value as JSON ("true", "500", `"white"`), …
func (c *Client) Command(id string, codeValues ...string) error {
	b := []byte(`{"commands":[`)
	for i := 0; i+1 < len(codeValues); i += 2 {
		if i > 0 {
			b = append(b, ',')
		}
		b = Quote(append(b, `{"code":`...), codeValues[i])
		b = append(append(append(b, `,"value":`...), codeValues[i+1]...), '}')
	}
	_, _, err := c.requestBody("POST", "/v1.1/m/thing/"+Escape(id)+"/commands", nil, append(b, "]}"...))
	if err == nil && c.Sent != nil {
		c.Sent(id, codeValues)
	}
	return err
}

// Took: a command's values into a thing's state (a string value unquoted: its status holds it as the cloud reads it).
func (t *Thing) Took(codeValues []string) {
	if t.Status == nil {
		t.Status = map[string]string{}
	}
	for i := 0; i+1 < len(codeValues); i += 2 {
		v := codeValues[i+1]
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		}
		t.Status[codeValues[i]] = v
	}
}

// Switch turns a light or switch on or off.
func (c *Client) Switch(t Thing, e Entity, on bool) error {
	if e.Kind != "light" && e.Kind != "switch" {
		return errors.New(t.Name + " is not a light or a switch")
	}
	return c.Command(t.ID, e.Code, strconv.FormatBool(on))
}

// SetBrightness sets a light's brightness in percent (0: off), on its own range.
func (c *Client) SetBrightness(t Thing, e Entity, pct int) error {
	if pct <= 0 && (e.Bright != "" || e.Colour != "") {
		return c.Switch(t, e, false)
	}
	cmd, err := t.brightnessCommand(e, pct)
	if err != nil {
		return err
	}
	return c.Command(t.ID, cmd...)
}

// brightnessCommand: a brightness above 0 (percent) on its own range; in colour, the colour's own value.
func (t Thing) brightnessCommand(e Entity, pct int) ([]string, error) {
	if e.Bright == "" && e.Colour == "" {
		return nil, errors.New(t.Name + " has no brightness")
	}
	if e.Colour != "" && (e.Bright == "" || t.Status[e.Mode] == modeColour) { // in colour: the colour's own value
		h, sat, _, ok := t.colourNow(e)
		if !ok {
			h, sat = 0, 0
		}
		hm, sm, vm := t.hsvMax(e)
		return []string{e.Code, "true", e.Colour, strconv.Quote(colourDoc(int(math.Round(h*float64(hm)/360)), pctOf(sat, sm), max(1, pctOf(float64(pct), vm))))}, nil
	}
	s := t.Specs[e.Bright]
	if s.Max <= s.Min {
		s.Min, s.Max = 10, 1000
	}
	v := s.Min + int(math.Round(float64(min(pct, 100))*float64(s.Max-s.Min)/100))
	if s.Step > 1 {
		v -= (v - s.Min) % s.Step
	}
	return []string{e.Code, "true", e.Bright, strconv.Itoa(v)}, nil
}

// Tuya's standard data points of a light's colour (its standard instruction set; Home Assistant's light reads the
// same): its colour, hue 0-360 with saturation and value on its own range (v2: 0-1000; the first: 0-255), and its
// work mode, white (by its colour temperature) or colour.
var (
	colourCodes = []string{"colour_data_v2", "colour_data"}
	modeCodes   = []string{"work_mode"}
)

const (
	modeWhite  = "white"
	modeColour = "colour"
	// a colour temperature's range when the light gives none in kelvin (Home Assistant's for Tuya: its temp_value's
	// range read as 2000 K to 6500 K)
	warmestK, coolestK = 2000, 6500
)

// Dims, Tints, Colours: what a light can do beyond on and off, by its own data points.
func (e Entity) Dims() bool    { return e.Bright != "" || e.Colour != "" }
func (e Entity) Tints() bool   { return e.Temp != "" }
func (e Entity) Colours() bool { return e.Colour != "" }

// hsvMax: a colour data point's maxima (its spec's, else Tuya's: v2 1000, the first 255).
func (t Thing) hsvMax(e Entity) (h, s, v int) {
	m := t.Specs[e.Colour].HSV
	h, s, v = m[0], m[1], m[2]
	def := 1000
	if e.Colour == "colour_data" {
		def = 255
	}
	if h <= 0 {
		h = 360
	}
	if s <= 0 {
		s = def
	}
	if v <= 0 {
		v = def
	}
	return
}

// colourNow: the light's colour as it is (hue in degrees, saturation and value in percent; false: none read).
func (t Thing) colourNow(e Entity) (h, s, v float64, ok bool) {
	doc := t.Status[e.Colour]
	if doc == "" {
		return 0, 0, 0, false
	}
	var c struct{ H, S, V *float64 }
	if json.Unmarshal([]byte(doc), &c) != nil || c.H == nil || c.S == nil || c.V == nil {
		return 0, 0, 0, false
	}
	hm, sm, vm := t.hsvMax(e)
	return *c.H * 360 / float64(hm), *c.S * 100 / float64(sm), *c.V * 100 / float64(vm), true
}

func colourDoc(h, s, v int) string {
	return `{"h":` + strconv.Itoa(h) + `,"s":` + strconv.Itoa(s) + `,"v":` + strconv.Itoa(v) + `}`
}

func pctOf(pct float64, max int) int {
	return int(math.Round(math.Max(0, math.Min(pct, 100)) * float64(max) / 100))
}

// SetColour sets a light's colour: hue in degrees, saturation in percent, at its brightness now (in colour, or its
// white's), or full; on, in colour mode.
func (c *Client) SetColour(t Thing, e Entity, hue, sat float64) error {
	cmd, err := t.colourCommand(e, hue, sat)
	if err != nil {
		return err
	}
	return c.Command(t.ID, cmd...)
}

func (t Thing) colourCommand(e Entity, hue, sat float64) ([]string, error) {
	if e.Colour == "" {
		return nil, errors.New(t.Name + " has no colour")
	}
	hm, sm, vm := t.hsvMax(e)
	v := 100.0
	if t.Status[e.Mode] == modeColour {
		if _, _, cv, ok := t.colourNow(e); ok && cv > 0 {
			v = cv
		}
	} else if b, ok := t.Brightness(e); ok && b > 0 {
		v = float64(b)
	}
	h := int(math.Round(math.Mod(math.Mod(hue, 360)+360, 360) * float64(hm) / 360))
	args := []string{e.Code, "true"}
	if e.Mode != "" {
		args = append(args, e.Mode, strconv.Quote(modeColour))
	}
	return append(args, e.Colour, strconv.Quote(colourDoc(h, pctOf(sat, sm), max(1, pctOf(v, vm))))), nil
}

// SetKelvin sets a light's white by its colour temperature (kelvin, on its range read as 2000 K to 6500 K); on, in
// white mode.
func (c *Client) SetKelvin(t Thing, e Entity, k int) error {
	cmd, err := t.kelvinCommand(e, k)
	if err != nil {
		return err
	}
	return c.Command(t.ID, cmd...)
}

func (t Thing) kelvinCommand(e Entity, k int) ([]string, error) {
	if e.Temp == "" {
		return nil, errors.New(t.Name + " has no colour temperature")
	}
	s := t.Specs[e.Temp]
	if s.Max <= s.Min {
		s.Min, s.Max = 0, 1000
	}
	f := math.Max(0, math.Min(1, float64(k-warmestK)/float64(coolestK-warmestK)))
	v := s.Min + int(math.Round(f*float64(s.Max-s.Min)))
	args := []string{e.Code, "true"}
	if e.Mode != "" {
		args = append(args, e.Mode, strconv.Quote(modeWhite))
	}
	return append(args, e.Temp, strconv.Itoa(v)), nil
}
