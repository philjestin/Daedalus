package printer

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/philjestin/daedalus/internal/model"
)

func TestBambuFanSpeedEncodings(t *testing.T) {
	for _, tc := range []struct{ name, fields string }{
		{"numbers", `"cooling_fan_speed":15,"big_fan1_speed":9,"big_fan2_speed":6,"heatbreak_fan_speed":3`},
		{"strings", `"cooling_fan_speed":"15","big_fan1_speed":"9","big_fan2_speed":"6","heatbreak_fan_speed":"3"`},
		{"mixed", `"cooling_fan_speed":"15","big_fan1_speed":9,"big_fan2_speed":"06","heatbreak_fan_speed":3`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var msg BambuMessage
			if err := json.Unmarshal([]byte(`{"print":{"gcode_state":"RUNNING","mc_percent":27,`+tc.fields+`}}`), &msg); err != nil {
				t.Fatal(err)
			}
			c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
			state := c.mergePrintStatus(msg.Print)
			if state.Status != model.PrinterStatusPrinting || state.Progress != 27 {
				t.Fatalf("lost job status: %+v", state)
			}
			got := [4]int{state.CoolingFanSpeed, state.AuxFanSpeed, state.ChamberFanSpeed, state.HeatbreakFanSpeed}
			if got != [4]int{100, 60, 40, 20} {
				t.Fatalf("unexpected fan percentages: %v", got)
			}
		})
	}
}

func TestBambuFanSpeedDeltas(t *testing.T) {
	c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
	b := &bambuBroker{t: t, open: true}
	c.mqttClient = b
	c.onConnect(b)
	var reports int
	c.SetStatusCallback(func(_ *model.PrinterState) { reports++ })
	// The state-bearing report must survive even if later messages only contain deltas.
	c.handleMessage(b, bambuReport{data: `{"print":{"gcode_state":"RUNNING","layer_num":12,"cooling_fan_speed":"15","big_fan1_speed":"9","big_fan2_speed":"6","heatbreak_fan_speed":"3"}}`})
	c.handleMessage(b, bambuReport{data: `{"print":{"mc_percent":28,"nozzle_temper":220,"cooling_fan_speed":"0","big_fan1_speed":0}}`})
	state, _ := c.GetStatus()
	if reports != 2 || state.Status != model.PrinterStatusPrinting || state.Progress != 28 || state.LayerNum != 12 || state.NozzleTemp != 220 {
		t.Fatalf("job did not survive partial reports: %d updates, %+v", reports, state)
	}
	if state.CoolingFanSpeed != 0 || state.AuxFanSpeed != 0 || state.ChamberFanSpeed != 40 || state.HeatbreakFanSpeed != 20 {
		t.Fatalf("explicit zero or missing fan merged incorrectly: %+v", state)
	}
	c.handleMessage(b, bambuReport{data: `{"print":{"gcode_state":"PAUSE","big_fan2_speed":null}}`})
	state, _ = c.GetStatus()
	if state.Status != model.PrinterStatusPaused || state.ChamberFanSpeed != 40 || state.HeatbreakFanSpeed != 20 {
		t.Fatalf("state-only report reset fan readings: %+v", state)
	}
}

func TestBambuInvalidFanDoesNotDiscardJob(t *testing.T) {
	for _, input := range []string{`""`, `"n/a"`, `"12x"`, `false`, `{}`, `[]`, `1.5`, `"999999999999999999999999"`} {
		t.Run(input, func(t *testing.T) {
			c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
			c.lastState.CoolingFanSpeed = 40
			data := fmt.Sprintf(`{"print":{"gcode_state":"RUNNING","cooling_fan_speed":%s,"mc_percent":23}}`, input)
			var m BambuMessage
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				t.Fatal(err)
			}
			s := c.mergePrintStatus(m.Print)
			if s.Status != model.PrinterStatusPrinting || s.Progress != 23 || s.CoolingFanSpeed != 40 {
				t.Fatalf("invalid fan damaged job or prior reading: %+v", s)
			}
		})
	}
	// Other fields and malformed JSON retain their existing validation.
	for _, bad := range []string{`{"print":{"mc_percent":"abc","cooling_fan_speed":"7"}}`, `{"print":{"cooling_fan_speed":}}`} {
		var m BambuMessage
		if json.Unmarshal([]byte(bad), &m) == nil {
			t.Fatalf("accepted invalid payload %s", bad)
		}
	}
}
