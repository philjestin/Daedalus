package printer

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/philjestin/daedalus/internal/model"
)

func TestManagerIgnoresLatePrinterUpdates(t *testing.T) {
	id := uuid.New()
	m := NewManager()
	c := NewBambuCloudClient(id, "test", "user", "token")
	m.clients[id] = c
	update := m.statusHandler(id, c)
	changes := 0
	m.OnStatusChange(func(_, _ *model.PrinterState) { changes++ })

	now := time.Now()
	current := &model.PrinterState{PrinterID: id, Status: model.PrinterStatusPrinting, UpdatedAt: now}
	update(current)
	// A delayed idle callback would otherwise trigger auto-dispatch.
	update(&model.PrinterState{PrinterID: id, Status: model.PrinterStatusIdle, UpdatedAt: now.Add(-time.Second)})
	if state, _ := m.GetState(id); state != current || changes != 1 {
		t.Error("an older update superseded the current print")
	}

	m.Disconnect(id)
	update(current)
	if _, err := m.GetState(id); err == nil || changes != 1 {
		t.Error("a queued callback restored a removed printer")
	}

	replacement := NewBambuCloudClient(id, "test", "user", "token")
	m.clients[id] = replacement
	m.statusHandler(id, replacement)(current)
	update(&model.PrinterState{PrinterID: id, Status: model.PrinterStatusError, UpdatedAt: now.Add(time.Second)})
	if state, _ := m.GetState(id); state != current || changes != 2 {
		t.Error("retired client reported a failure on the replacement connection")
	}
}
