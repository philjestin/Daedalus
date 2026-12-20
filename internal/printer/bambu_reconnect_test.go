package printer

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/philjestin/daedalus/internal/model"
)

// Paho reuses the same Client for each connection to the broker.
type bambuBroker struct {
	mqtt.Client
	t           *testing.T
	open        bool
	subErr      error
	subCode     byte
	timeout     bool
	onSubscribe func()
	subs        int
	commands    []BambuCommand
}

type bambuToken struct {
	mqtt.Token
	err     error
	code    byte
	timeout bool
}

func (b bambuToken) Wait() bool                     { return true }
func (b bambuToken) WaitTimeout(time.Duration) bool { return !b.timeout }
func (b bambuToken) Error() error                   { return b.err }
func (b bambuToken) Result() map[string]byte        { return map[string]byte{"device/test/report": b.code} }

// IsConnected remains true while Paho is trying to reconnect.
func (b *bambuBroker) IsConnected() bool      { return true }
func (b *bambuBroker) IsConnectionOpen() bool { return b.open }
func (b *bambuBroker) Disconnect(uint)        { b.open = false }

func (b *bambuBroker) Subscribe(topic string, qos byte, handler mqtt.MessageHandler) mqtt.Token {
	if topic != "device/test/report" || qos != 0 || handler != nil {
		b.t.Fatalf("unexpected subscription to %q at QoS %d", topic, qos)
	}
	b.subs++
	if b.onSubscribe != nil {
		b.onSubscribe()
	}
	return bambuToken{err: b.subErr, code: b.subCode, timeout: b.timeout}
}

func (b *bambuBroker) Publish(topic string, qos byte, retained bool, payload any) mqtt.Token {
	if !b.open || b.subs == 0 || topic != "device/test/request" || qos != 1 || retained {
		b.t.Fatalf("unexpected publish to %q at QoS %d (retained=%v)", topic, qos, retained)
	}
	var cmd BambuCommand
	if err := json.Unmarshal(payload.([]byte), &cmd); err != nil {
		b.t.Fatal(err)
	}
	b.commands = append(b.commands, cmd)
	return bambuToken{}
}

type bambuReport struct {
	mqtt.Message
	data string
}

func (r bambuReport) Payload() []byte { return []byte(r.data) }

func TestBambuReconnectRefreshesStatus(t *testing.T) {
	for mode, c := range map[string]*BambuClient{
		"cloud": NewBambuCloudClient(uuid.New(), "test", "user", "token"),
		"LAN":   NewBambuClient(uuid.New(), "localhost", "code", "test"),
	} {
		t.Run(mode, func(t *testing.T) {
			b := &bambuBroker{t: t, open: true}
			c.mqttClient = b
			c.onConnect(b)
			if len(b.commands) != 1 || b.commands[0].Pushing == nil {
				t.Fatal("missing initial status request")
			}
			b.subs, b.commands = 0, nil
			for cycle := 1; cycle <= 2; cycle++ {
				b.open = false
				c.onConnectionLost(b, errors.New("network down"))
				b.open = true
				c.onConnect(b)
				if b.subs != cycle || len(b.commands) != cycle {
					t.Fatalf("after %d reconnects got %d subscriptions and %d commands", cycle, b.subs, len(b.commands))
				}
				cmd := b.commands[cycle-1]
				if cmd.Pushing == nil || cmd.Pushing.Command != "pushall" || cmd.Pushing.Sequence == "" || cmd.Print != nil || cmd.System != nil {
					t.Fatalf("expected only a status request, got %+v", cmd)
				}
			}
			if err := c.PauseJob(); err != nil {
				t.Fatalf("command path still offline: %v", err)
			}
		})
	}
}

func TestBambuReconnectStartsWithFreshState(t *testing.T) {
	c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
	b := &bambuBroker{t: t, open: true}
	c.mqttClient = b
	var state *model.PrinterState
	c.SetStatusCallback(func(s *model.PrinterState) { state = s })
	c.onConnect(b)
	c.handleMessage(b, bambuReport{data: `{"print":{"gcode_state":"RUNNING","subtask_name":"old","task_id":"1","mc_percent":6,"mc_remaining_time":120,"nozzle_temper":217,"layer_num":1,"ams":{}}}`})
	prev := state
	b.open = false
	c.onConnectionLost(b, errors.New("network down"))
	if prev == nil || prev.Status != model.PrinterStatusPrinting || prev.CurrentFile != "old" {
		t.Fatal("connection loss mutated a previously delivered snapshot")
	}
	if state.Status != model.PrinterStatusOffline || state.PrinterID != c.printerID || state.CurrentFile != "" || state.TaskID != "" || state.Progress != 0 || state.TimeLeft != 0 || state.NozzleTemp != 0 || state.LayerNum != 0 || state.AMS != nil {
		t.Fatalf("offline snapshot retained old data: %+v", state)
	}
	b.open = true
	c.onConnect(b)
	c.handleMessage(b, bambuReport{data: `{"print":{"nozzle_temper":220}}`})
	if state.Status != model.PrinterStatusOffline || state.CurrentFile != "" || state.TimeLeft != 0 || state.NozzleTemp != 220 {
		t.Fatalf("partial report inherited old print: %+v", state)
	}
	c.handleMessage(b, bambuReport{data: `{"print":{"gcode_state":"RUNNING","subtask_name":"new","task_id":"2"}}`})
	c.onConnectionLost(b, errors.New("late loss callback from previous connection"))
	if state.Status != model.PrinterStatusPrinting || state.CurrentFile != "new" || state.TaskID != "2" || state.NozzleTemp != 220 {
		t.Fatalf("fresh report lost: %+v", state)
	}
}

func TestBambuReconnectRequiresSubscription(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		code    byte
		timeout bool
	}{
		{name: "subscribe error", err: errors.New("unavailable")},
		{name: "broker rejection", code: 0x80},
		{name: "timeout", timeout: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
			b := &bambuBroker{t: t, open: true, subErr: tc.err, subCode: tc.code, timeout: tc.timeout}
			c.mqttClient = b
			c.onConnect(b)
			if c.PauseJob() == nil || len(b.commands) > 0 {
				t.Fatal("published despite failed subscription")
			}
			b.subErr, b.subCode, b.timeout = nil, 0, false
			c.onConnect(b)
			if len(b.commands) != 1 {
				t.Fatal("next connection did not refresh")
			}
		})
	}
}

func TestBambuDisconnectDuringSubscribe(t *testing.T) {
	c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
	b := &bambuBroker{t: t, open: true}
	c.mqttClient = b
	b.onSubscribe = func() {
		if err := c.Disconnect(); err != nil {
			t.Fatal(err)
		}
	}
	c.onConnect(b)
	b.open = true
	c.onConnect(b)
	c.handleMessage(b, bambuReport{data: `{"print":{"gcode_state":"RUNNING"}}`})
	state, _ := c.GetStatus()
	if state.Status != model.PrinterStatusOffline || b.subs != 1 || len(b.commands) > 0 || c.PauseJob() == nil {
		t.Fatal("late callback revived a disconnected printer")
	}
}

func TestBambuRejectsCommandsWhileReconnecting(t *testing.T) {
	c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
	b := &bambuBroker{t: t, open: true}
	c.mqttClient = b
	c.onConnect(b)
	b.open = false // The socket closed before the loss callback ran.
	if c.PauseJob() == nil {
		t.Fatal("accepted command while reconnecting")
	}
}

// A slow SUBACK from an older session must not open the command path when
// the new session on the very same Paho client failed to subscribe.
func TestBambuLateSubscriptionAck(t *testing.T) {
	c := NewBambuCloudClient(uuid.New(), "test", "user", "token")
	b := &bambuBroker{t: t, open: true}
	c.mqttClient = b
	b.onSubscribe = func() {
		b.onSubscribe = nil
		b.open = false
		c.onConnectionLost(b, errors.New("network down"))
		b.open = true
		b.subCode = 0x80
		c.onConnect(b)
		b.subCode = 0
	}
	c.onConnect(b)
	if b.subs != 2 || len(b.commands) != 0 || c.PauseJob() == nil {
		t.Fatal("accepted a stale subscription acknowledgment")
	}
}
