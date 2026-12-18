package tuya

import (
	"strings"
	"testing"
)

// A light's colour and white by Tuya's standard data points, on its own ranges: on, in colour mode, its hue and
// saturation, at its brightness now; on, in white mode, its colour temperature from kelvin; its brightness in colour
// is the colour's own value. A light of the first colour data point (0-255) is scaled to it. CONTROLs: a light with
// on and off only has no colour, no white, no brightness, and says so; its entity offers none of them.
func TestALightsColourAndWhiteByItsOwnDataPoints(t *testing.T) {
	has := func(st map[string]string, sp map[string]Spec) func(string) bool {
		return func(c string) bool { _, a := st[c]; _, b := sp[c]; return a || b }
	}
	st := map[string]string{"switch_led": "true", "work_mode": "white", "bright_value": "505", "temp_value": "0",
		"colour_data_v2": `{"h":0,"s":0,"v":1000}`}
	sp := map[string]Spec{"bright_value": {Type: "Integer", Min: 10, Max: 1000}, "temp_value": {Type: "Integer", Min: 0, Max: 1000},
		"colour_data_v2": {Type: "Json", HSV: [3]int{360, 1000, 1000}}, "work_mode": {Type: "Enum"}}
	l := Thing{Name: "invented light", Category: "xdd", Online: true, Status: st, Specs: sp}
	l.Entities = entities("xdd", has(st, sp))
	e := l.Entities[0]
	if e.Code != "switch_led" || e.Colour != "colour_data_v2" || e.Mode != "work_mode" || !e.Dims() || !e.Tints() || !e.Colours() {
		t.Fatalf("its light: %+v", e)
	}
	amber, err := l.colourCommand(e, 30, 100) // at its white's brightness now, 50 %
	if want := `switch_led true work_mode "colour" colour_data_v2 "{\"h\":30,\"s\":1000,\"v\":500}"`; err != nil || strings.Join(amber, " ") != want {
		t.Errorf("amber: %q %v, want %s", amber, err, want)
	}
	warm, err := l.kelvinCommand(e, 2700)
	if want := `switch_led true work_mode "white" temp_value 156`; err != nil || strings.Join(warm, " ") != want {
		t.Errorf("a warm white: %q %v, want %s", warm, err, want)
	}
	st["work_mode"], st["colour_data_v2"] = "colour", `{"h":30,"s":1000,"v":500}`
	dim, err := l.brightnessCommand(e, 20)
	if want := `switch_led true colour_data_v2 "{\"h\":30,\"s\":1000,\"v\":200}"`; err != nil || strings.Join(dim, " ") != want {
		t.Errorf("dimmed in colour: %q %v, want %s", dim, err, want)
	}
	st["colour_data_v2"] = `{"h":30,"s":1000,"v":300}` // in colour at 30 %: a new colour keeps it, not its white's 50 %
	if c, _ := l.colourCommand(e, 200, 50); strings.Join(c, " ") != `switch_led true work_mode "colour" colour_data_v2 "{\"h\":200,\"s\":500,\"v\":300}"` {
		t.Errorf("a new colour at the colour's brightness: %q", c)
	}
	st["work_mode"] = "white"
	if dim, _ := l.brightnessCommand(e, 20); strings.Join(dim, " ") != "switch_led true bright_value 208" {
		t.Errorf("CONTROL: dimmed in white: %q", dim)
	}
	// the first colour data point: 0-255
	old := Thing{Name: "an older light", Category: "dj", Status: map[string]string{"switch_led": "false", "colour_data": `{"h":0,"s":0,"v":255}`},
		Specs: map[string]Spec{"colour_data": {Type: "Json"}}}
	old.Entities = entities("dj", has(old.Status, old.Specs))
	if c, err := old.colourCommand(old.Entities[0], 120, 50); err != nil || strings.Join(c, " ") != `switch_led true colour_data "{\"h\":120,\"s\":128,\"v\":255}"` {
		t.Errorf("an older light's green: %q %v", c, err)
	}
	// CONTROL: on and off only
	plain := Thing{Name: "plain light", Category: "dj", Status: map[string]string{"switch_led": "false"}, Specs: map[string]Spec{}}
	plain.Entities = entities("dj", has(plain.Status, plain.Specs))
	p := plain.Entities[0]
	if p.Dims() || p.Tints() || p.Colours() {
		t.Errorf("CONTROL: on and off only offers more: %+v", p)
	}
	if _, err := plain.colourCommand(p, 30, 100); err == nil {
		t.Error("CONTROL: a colour for a light without one")
	}
	if _, err := plain.kelvinCommand(p, 2700); err == nil {
		t.Error("CONTROL: a white for a light without one")
	}
	if _, err := plain.brightnessCommand(p, 50); err == nil {
		t.Error("CONTROL: a brightness for a light without one")
	}
}

// A light in colour, made white again and then brighter (the bedroom light, 2026-12-18): the white's colour temperature
// taken into its state (Took, as the client's Sent gives it), the brightness goes to its white, not back to its colour;
// and its brightness is read as it shows, in colour the colour's own value. CONTROL: without the state following the
// command, the brightness went to the colour (the light back in its colour), and the reading was its white's.
func TestAWhiteAfterAColourThenItsBrightness(t *testing.T) {
	light := func() Thing {
		st := map[string]string{"switch_led": "true", "work_mode": "colour", "bright_value": "350", "temp_value": "0",
			"colour_data_v2": `{"h":240,"s":1000,"v":350}`}
		sp := map[string]Spec{"bright_value": {Type: "Integer", Min: 0, Max: 1000}, "temp_value": {Type: "Integer", Min: 0, Max: 1000},
			"colour_data_v2": {Type: "Json", HSV: [3]int{360, 1000, 1000}}, "work_mode": {Type: "Enum"}}
		l := Thing{Name: "invented light", Category: "xdd", Online: true, Status: st, Specs: sp}
		l.Entities = entities("xdd", func(c string) bool { _, a := st[c]; _, b := sp[c]; return a || b })
		return l
	}
	l := light()
	e := l.Entities[0]
	l.Status["colour_data_v2"] = `{"h":240,"s":1000,"v":900}`
	if b, ok := l.Brightness(e); !ok || b != 90 {
		t.Errorf("in colour, its brightness is the colour's: %d %v", b, ok)
	}
	l = light()
	white, err := l.kelvinCommand(e, 4000)
	if err != nil {
		t.Fatal(err)
	}
	l.Took(white)
	if l.Status["work_mode"] != "white" {
		t.Fatalf("the mode taken: %v", l.Status)
	}
	bright, _ := l.brightnessCommand(e, 90)
	if got := strings.Join(bright, " "); got != "switch_led true bright_value 900" {
		t.Errorf("after the white, its brightness: %s", got)
	}
	l.Took(bright)
	if b, _ := l.Brightness(e); b != 90 {
		t.Errorf("read back: %d", b)
	}
	// CONTROL: the state not following the white command, as before
	stale := light()
	if got, _ := stale.brightnessCommand(e, 90); !strings.Contains(strings.Join(got, " "), "colour_data_v2") {
		t.Errorf("CONTROL: with the mode still colour, the brightness is the colour's: %v", got)
	}
}
