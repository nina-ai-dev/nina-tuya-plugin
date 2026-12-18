package tuya

import "testing"

// A device's thermometer by its own specifications, whatever its category: a gas sensor that reports a °C data point
// Home Assistant's table does not name has a temperature, read as a thermometer's is (scaled by its spec). CONTROLs:
// a data point in °C it does not report, and one in another unit, are none; a thermometer the table names is not
// read twice.
func TestAGasSensorsThermometerIsRead(t *testing.T) {
	gas := Thing{Online: true, Category: "rqbj",
		Status: map[string]string{"gas_sensor_status": "normal", "gas_sensor_value": "0", "invented_temp": "215", "invented_level": "7"},
		Specs: map[string]Spec{"invented_temp": {Type: "Integer", Unit: celsius, Scale: 1}, "invented_level": {Type: "Integer", Unit: "%"},
			"unreported_temp": {Type: "Integer", Unit: celsius}}}
	gas.Entities = entities("rqbj", func(c string) bool { _, ok := gas.Status[c]; return ok })
	if n := len(gauges(gas)); n != 1 {
		t.Fatalf("CONTROL: only the reported °C data point is a thermometer, %d", n)
	}
	gas.Entities = append(gas.Entities, gauges(gas)...)
	r := gas.Reading()
	if r.Temperature == nil || *r.Temperature != 21.5 {
		t.Fatalf("the gas sensor's temperature: %v (entities %+v)", r.Temperature, gas.Entities)
	}
	if b, _ := gas.Brief(); b != "OK" {
		t.Errorf("CONTROL: its brief stays the gas's: %q", b)
	}
	th := Thing{Online: true, Category: "wsdcg", Status: map[string]string{"va_temperature": "246"},
		Specs: map[string]Spec{"va_temperature": {Type: "Integer", Unit: celsius, Scale: 1}}}
	th.Entities = entities("wsdcg", func(c string) bool { _, ok := th.Status[c]; return ok })
	if n := len(gauges(th)); n != 0 {
		t.Fatalf("CONTROL: the table's own thermometer read twice: %d", n)
	}
}
