package tuya

import "testing"

// Her Home card's few words: a gas sensor says OK until it detects gas; a light its on and brightness, or off; a
// sensor of the air its temperature and humidity. CONTROL: an offline device says offline, not OK.
func TestADeviceInAFewWords(t *testing.T) {
	gas := Thing{Online: true, Category: "rqbj", Entities: entities("rqbj", func(c string) bool { return c == "gas_sensor_status" || c == "gas_sensor_value" }),
		Status: map[string]string{"gas_sensor_status": "normal", "gas_sensor_value": "0"}}
	if b, alarm := gas.Brief(); b != "OK" || alarm {
		t.Errorf("gas clear: %q %v", b, alarm)
	}
	gas.Status["gas_sensor_status"] = "alarm"
	if b, alarm := gas.Brief(); b != "gas detected" || !alarm {
		t.Errorf("gas: %q %v", b, alarm)
	}
	gas.Online = false
	if b, _ := gas.Brief(); b != "offline" {
		t.Errorf("CONTROL: offline: %q", b)
	}
	light := Thing{Online: true, Category: "dj", Entities: entities("dj", func(c string) bool { return c == "switch_led" }),
		Status: map[string]string{"switch_led": "false"}}
	if b, _ := light.Brief(); b != "off" {
		t.Errorf("light: %q", b)
	}
	th := Thing{Online: true, Category: "wsdcg", Entities: entities("wsdcg", func(c string) bool { return c == "va_temperature" || c == "va_humidity" }),
		Status: map[string]string{"va_temperature": "246", "va_humidity": "43"}}
	if b, _ := th.Brief(); b != "24.6 °C, 43 %" {
		t.Errorf("air: %q", b)
	}
}
