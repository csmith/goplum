package goplum

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"
)

const maxTombStoneAge = 10 * time.Minute

type TombStone struct {
	Time   time.Time                 `json:"Time"`
	Checks map[string]CheckTombStone `json:"Checks"`
}

type CheckTombStone struct {
	LastRun       time.Time       `json:"LastRun"`
	Settled       bool            `json:"Settled"`
	State         CheckState      `json:"State"`
	Suspended     bool            `json:"Suspended"`
	LastAlertTime time.Time       `json:"last_alert_time,omitzero"`
	History       ResultHistory   `json:"History"`
	PluginState   json.RawMessage `json:"plugin_state,omitempty"`
}

func NewTombStone(checks map[string]*ScheduledCheck) *TombStone {
	ts := &TombStone{
		Time:   time.Now(),
		Checks: make(map[string]CheckTombStone),
	}

	for i := range checks {
		var state []byte
		check := checks[i]

		if stateful, ok := check.Check.(Stateful); ok {
			var err error
			state, err = json.Marshal(stateful.Save())
			if err != nil {
				slog.Error("Unable to save state of check", "check", check.Name, "error", err)
			}
		}

		check.mu.Lock()
		ts.Checks[check.Name] = CheckTombStone{
			LastRun:       check.LastRun,
			Settled:       check.Settled,
			State:         check.State,
			Suspended:     check.Suspended,
			LastAlertTime: check.LastAlertTime,
			History:       check.History,
			PluginState:   state,
		}
		check.mu.Unlock()
	}

	return ts
}

func LoadTombStone(path string) (*TombStone, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	defer f.Close()
	tombStone := &TombStone{}

	return tombStone, json.NewDecoder(f).Decode(tombStone)
}

func (ts *TombStone) Save(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(0600))
	if err != nil {
		return err
	}

	defer f.Close()

	return json.NewEncoder(f).Encode(ts)
}

func (ts *TombStone) Restore(checks map[string]*ScheduledCheck) error {
	age := time.Since(ts.Time)
	if age >= maxTombStoneAge {
		return fmt.Errorf("tombstone too old: %s", ts.Time)
	}
	if age < 0 {
		return fmt.Errorf("tombstone is from the future: %s", ts.Time)
	}

	for i := range checks {
		check := checks[i]
		if saved, ok := ts.Checks[check.Name]; ok {
			for _, result := range saved.History {
				if result != nil {
					cleanText(result)
				}
			}

			check.mu.Lock()
			check.LastRun = saved.LastRun
			check.Settled = saved.Settled
			check.State = saved.State
			check.Suspended = saved.Suspended
			check.LastAlertTime = saved.LastAlertTime
			check.History = saved.History
			check.mu.Unlock()

			if stateful, ok := check.Check.(Stateful); ok && saved.PluginState != nil {
				stateful.Restore(
					func(i any) {
						if err := json.Unmarshal(saved.PluginState, i); err != nil {
							slog.Warn("Unable to restore state of check", "check", check.Name, "error", err)
						}
					},
				)
			}
		}
	}

	return nil
}

type plainResult Result

// storedResult is a Result whose facts keep their types when saved, which plain JSON values wouldn't.
type storedResult struct {
	plainResult
	Facts map[Fact]storedFact `json:"facts,omitempty"`
}

func (h ResultHistory) MarshalJSON() ([]byte, error) {
	var stored [len(h)]*storedResult
	for i, r := range h {
		if r == nil {
			continue
		}
		stored[i] = &storedResult{plainResult: plainResult(*r), Facts: make(map[Fact]storedFact, len(r.Facts))}
		for name, value := range r.Facts {
			stored[i].Facts[name] = storedFact{value}
		}
	}
	return json.Marshal(stored)
}

func (h *ResultHistory) UnmarshalJSON(b []byte) error {
	var stored [len(h)]*storedResult
	if err := json.Unmarshal(b, &stored); err != nil {
		return err
	}

	*h = ResultHistory{}
	for i, s := range stored {
		if s == nil {
			continue
		}
		r := Result(s.plainResult)
		if len(s.Facts) > 0 {
			r.Facts = make(map[Fact]any, len(s.Facts))
			for name, fact := range s.Facts {
				r.Facts[name] = fact.value
			}
		}
		h[i] = &r
	}
	return nil
}

type storedFact struct {
	value any
}

type typedFact struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (f storedFact) MarshalJSON() ([]byte, error) {
	switch v := f.value.(type) {
	case int64:
		return json.Marshal(typedFact{Type: "int", Value: strconv.FormatInt(v, 10)})
	case float64:
		return json.Marshal(typedFact{Type: "float", Value: strconv.FormatFloat(v, 'g', -1, 64)})
	case time.Duration:
		return json.Marshal(typedFact{Type: "duration", Value: strconv.FormatInt(int64(v), 10)})
	default:
		return json.Marshal(v)
	}
}

func (f *storedFact) UnmarshalJSON(b []byte) error {
	var typed typedFact
	if err := json.Unmarshal(b, &typed); err == nil {
		switch typed.Type {
		case "int":
			v, err := strconv.ParseInt(typed.Value, 10, 64)
			f.value = v
			return err
		case "float":
			v, err := strconv.ParseFloat(typed.Value, 64)
			f.value = v
			return err
		case "duration":
			v, err := strconv.ParseInt(typed.Value, 10, 64)
			f.value = time.Duration(v)
			return err
		}
	}

	// State saved by older versions has untyped numbers.
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	if err := decoder.Decode(&f.value); err != nil {
		return err
	}
	if n, ok := f.value.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			f.value = i
			return nil
		}
		v, err := n.Float64()
		f.value = v
		return err
	}
	return nil
}
