package plugin

// Its part of her home (nina-live app/homes.go): Nina keeps the home (its map, her world, her rules); this plugin is one
// of its providers. A device the person gave a room joins her home's map (a light, a thermometer), her rules' commands
// to it come back here (nina_home_do), and its readings go to her world as any home's do (home_event), under the
// entities it named: light.tuya_ID, sensor.tuya_ID_temperature, sensor.tuya_ID_humidity. Her home's rooms come from
// her (the home facility), for its card to offer.

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

// room: the room the person gave a device ("" none): their name for it.
func (p *Plugin) room(id string) string {
	for _, s := range p.sensors {
		if s.ID == id {
			return s.Name
		}
	}
	return ""
}

func entityOf(domain, id, suffix string) string {
	e := domain + ".tuya_" + strings.ToLower(id)
	if suffix != "" {
		e += "_" + suffix
	}
	return e
}

// classed: a device's sensor of a class (nil: none).
func classed(t tuya.Thing, class string) *tuya.Entity {
	for i, e := range t.Entities {
		if e.Kind == "sensor" && e.Class == class {
			return &t.Entities[i]
		}
	}
	return nil
}

// homeDevices: its devices for her home's map (nina_home_discover's answer).
func (p *Plugin) homeDevices() ([]byte, error) {
	if p.cli == nil {
		return nil, errors.New("not signed in to Smart Life")
	}
	if p.things == nil {
		p.refresh()
	}
	if p.things == nil {
		return nil, errors.New("its devices not read")
	}
	b := append(make([]byte, 0, 2048), `{"devices":[`...)
	n, rooms := 0, 0
	dev := func(kind string, t tuya.Thing, kv ...string) {
		if n > 0 {
			b = append(b, ',')
		}
		n++
		b = tuya.Quote(append(b, `{"kind":`...), kind)
		b = tuya.Quote(append(b, `,"name":`...), t.Name)
		b = tuya.Quote(append(b, `,"room":`...), p.room(t.ID))
		for i := 0; i+1 < len(kv); i += 2 {
			b = tuya.Quote(append(append(append(b, ',', '"'), kv[i]...), '"', ':'), kv[i+1])
		}
		b = append(b, '}')
	}
	for _, t := range p.things {
		if p.room(t.ID) != "" {
			rooms++
		}
		if e := actuator(t); e != nil && e.Kind == "light" {
			dev("light", t, "entity", entityOf("light", t.ID, ""))
		}
		if classed(t, "temperature") != nil {
			hum := ""
			if classed(t, "humidity") != nil {
				hum = entityOf("sensor", t.ID, "humidity")
			}
			dev("thermometer", t, "temperature", entityOf("sensor", t.ID, "temperature"), "humidity", hum)
		}
	}
	b = p.kinds(append(b, `],"kinds":`...))
	b = append(b, `,"summary":`...)
	b = tuya.Quote(b, strconv.Itoa(len(p.things))+" devices, "+strconv.Itoa(rooms)+" with a room")
	b = p.worldHome(append(b, `,"home":`...))
	return append(b, '}'), nil
}

// kinds: each of its devices by its own label, its category (its port's known_as says the kind each label names),
// under every name tuya_control takes it by: its ID, Tuya's name, the person's (nina-live declares each: a deed that
// depends on the kind is then that kind's, and one on a device of a category its port names no kind of is declined).
func (p *Plugin) kinds(b []byte) []byte {
	b = append(b, '[')
	for i, t := range p.things {
		if i > 0 {
			b = append(b, ',')
		}
		b = tuya.Quote(append(b, `{"label":`...), t.Category)
		b = append(b, `,"names":[`...)
		names := []string{t.ID, t.Name}
		for _, s := range p.sensors {
			if s.ID == t.ID && s.Name != "" {
				names = append(names, s.Name)
			}
		}
		var seen []string
		for _, n := range append(names, p.label(t)) {
			if n == "" || slices.Contains(seen, n) {
				continue
			}
			if len(seen) > 0 {
				b = append(b, ',')
			}
			seen = append(seen, n)
			b = tuya.Quote(b, n)
		}
		b = append(b, `]}`...)
	}
	return append(b, ']')
}

// worldHome: its devices as the semantic world's discovered event takes them (nina-narratives
// methodology/HOME-MODEL.md step 6; its source is hers to give). It has no rooms of its own: a room is the person's
// name for it (its uid that name in lower case), with the readings of the thermometer in it; a light in it is a
// device switched on and off, its brightness a level when it dims. A device the person gave no room is not her home's (as for her map).
func (p *Plugin) worldHome(b []byte) []byte {
	type room struct{ name, temp, hum string }
	var order []string
	rooms := map[string]*room{}
	in := func(t tuya.Thing) *room {
		name := strings.TrimSpace(p.room(t.ID))
		if name == "" {
			return nil
		}
		uid := strings.ToLower(name)
		if rooms[uid] == nil {
			rooms[uid] = &room{name: name}
			order = append(order, uid)
		}
		return rooms[uid]
	}
	b = append(b, `{"devices":[`...)
	n := 0
	for _, t := range p.things {
		r := in(t)
		if r == nil {
			continue
		}
		if e := actuator(t); e != nil && e.Kind == "light" {
			if n > 0 {
				b = append(b, ',')
			}
			n++
			b = tuya.Quote(append(b, `{"uid":`...), t.ID)
			b = tuya.Quote(append(b, `,"name":`...), t.Name)
			b = tuya.Quote(append(b, `,"room":`...), strings.ToLower(r.name))
			b = tuya.Quote(append(b, `,"kind":"light","entity":`...), entityOf("light", t.ID, ""))
			if e.Dims() { // its brightness a level of hers (Home Assistant's light vocabulary: brightness_pct, as its plugin's)
				b = append(b, `,"can":["power","level"],"levels":{"brightness":{"from":"brightness_pct","min":0,"max":100}}`...)
			} else {
				b = append(b, `,"can":["power"]`...)
			}
			b = append(b, `,"read":{"power":{"off":"off","*":"on"}}}`...)
		}
		if classed(t, "temperature") != nil && r.temp == "" {
			r.temp = entityOf("sensor", t.ID, "temperature")
			if classed(t, "humidity") != nil {
				r.hum = entityOf("sensor", t.ID, "humidity")
			}
		}
	}
	b = append(b, `],"rooms":[`...)
	for i, uid := range order {
		r := rooms[uid]
		if i > 0 {
			b = append(b, ',')
		}
		b = tuya.Quote(append(b, `{"uid":`...), uid)
		b = tuya.Quote(append(b, `,"name":`...), r.name)
		if r.temp != "" {
			b = tuya.Quote(append(b, `,"temperature":`...), r.temp)
		}
		if r.hum != "" {
			b = tuya.Quote(append(b, `,"humidity":`...), r.hum)
		}
		b = append(b, '}')
	}
	return append(b, `]}`...)
}

// homeDo: a rule's command to one of its lights (its entity): {"ok":…}.
func (p *Plugin) homeDo(args []byte) string {
	arg := func(k string) string { return strings.TrimSpace(tuya.Str(p.H, args, k)) }
	entity, op := arg("entity"), arg("op")
	value := arg("value")
	if a := arg("act"); a == "turn_on" || a == "turn_off" { // an order of the world's (her subject packages)
		op = strings.TrimPrefix(a, "turn_")
	} else if a == "set" && arg("what") == "brightness" { // a level of hers set (its value in percent)
		op = "brightness"
	}
	if op == opHS { // [hue, saturation]: her device layer's colour (Home Assistant's light vocabulary)
		value = arg("value.0") + "," + arg("value.1")
	}
	for _, t := range p.things {
		if entityOf("light", t.ID, "") == entity && slices.Contains(lightOps, op) {
			if _, err := p.control(t.ID, op, value); err != nil {
				p.H.Log("her rules' " + op + " to " + t.Name + ": " + err.Error())
				return `{"ok":false}`
			}
			return `{"ok":true}`
		}
	}
	return `{"ok":false}`
}

// her device layer's light ops (Home Assistant's light vocabulary, as her glow host sends them): on, off, brightness
// (percent), kelvin (a white's colour temperature), hs ([hue in degrees, saturation in percent]). A light without one
// answers not ok, and the asker falls back (on, its brightness).
const opHS = "hs"

var lightOps = []string{"on", "off", "brightness", "kelvin", opHS}

// homeState: what her world reads of a device (entity → state), its unit.
type homeState struct{ entity, state, unit, class, pct string } // pct: a light's brightness_pct, on

func (p *Plugin) homeStates(t tuya.Thing) []homeState {
	var out []homeState
	if p.room(t.ID) == "" { // not in her home's map
		return nil
	}
	if e := actuator(t); e != nil && e.Kind == "light" {
		s := "off"
		if !t.Online {
			s = "unavailable"
		} else if t.IsOn(*e) {
			s = "on"
		}
		pct := ""
		if b, ok := t.Brightness(*e); ok && s == "on" {
			pct = strconv.Itoa(b)
		}
		out = append(out, homeState{entityOf("light", t.ID, ""), s, "", "", pct})
	}
	for _, class := range []string{"temperature", "humidity"} {
		e := classed(t, class)
		if e == nil {
			continue
		}
		s := "unavailable"
		if v, ok := t.Number(e.Code); ok && t.Online {
			s = strconv.FormatFloat(v, 'f', -1, 64)
		}
		unit := "°C"
		if class == "humidity" {
			unit = "%"
		}
		out = append(out, homeState{entityOf("sensor", t.ID, class), s, unit, class, ""})
	}
	return out
}

// toHome: its devices' states to her world, each when it changed or half an hour after it was last given (her world
// grows unsure of a reading nobody repeats).
func (p *Plugin) toHome() {
	now := p.H.Now()
	if p.sent == nil {
		p.sent = map[string]sent{}
	}
	for _, t := range p.things {
		for _, s := range p.homeStates(t) {
			if was, ok := p.sent[s.entity]; ok && was.state == s.state+s.pct && now.Sub(was.at) < 30*time.Minute {
				continue
			}
			b := tuya.Quote(append(make([]byte, 0, 256), `{"event":{"kind":"ha_state","ha":{"entity_id":`...), s.entity)
			b = tuya.Quote(append(b, `,"state":`...), s.state)
			b = append(b, `,"attributes":{`...)
			if s.unit != "" {
				b = tuya.Quote(append(b, `"unit_of_measurement":`...), s.unit)
				b = tuya.Quote(append(b, `,"device_class":`...), s.class)
			}
			if s.pct != "" { // a light's (it has no unit): its brightness, as Home Assistant's lights give it
				b = append(append(b, `"brightness_pct":`...), s.pct...)
			}
			b = append(b, `}}}}`...) // its attributes, the state, the event, the arg
			if err := p.H.Tell("home_event", b); err != nil {
				if e := err.Error(); !strings.Contains(e, "not her home") && !strings.Contains(e, "not a plugin's action") { // not one of her home's providers here: nothing to do
					p.H.Log("her home: " + err.Error())
				}
				continue
			}
			p.sent[s.entity] = sent{s.state + s.pct, now}
		}
	}
}

// rooms changed: a device given a room, moved, added or taken away on its card. Her home's map comes from its
// providers' discoveries, so it asks her for one again now (home_rediscover, as Home Assistant's plugin asks after a
// reconnect), not at her next start (the user, 2026-12-18: the T&H sensor moved from the kitchen to the living room;
// her map kept it in the kitchen). Not one of her home's providers here: nothing to ask.
func (p *Plugin) roomsChanged() {
	if err := p.H.Tell("home_rediscover", []byte("{}")); err != nil {
		if e := err.Error(); !strings.Contains(e, "not her home") && !strings.Contains(e, "not a plugin's action") {
			p.H.Log("her home: " + e)
		}
	}
}

type sent struct {
	state string
	at    time.Time
}

// homeRooms: her home's rooms as she knows them (JSON; "[]" when she does not say).
func (p *Plugin) homeRooms() []byte {
	n, err := p.H.Home("rooms", roomsBuf[:])
	if err != nil {
		return []byte("[]")
	}
	return roomsBuf[:n]
}

var roomsBuf [16 << 10]byte
