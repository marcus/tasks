package record

import "encoding/json"

// MaxChainDays spans the four-digit Gregorian calendar and bounds day math
// before a caller checks the actual completion date.
const MaxChainDays = 3652058

// ChainLink belongs to one task. A final step without a successor still
// needs a marker while it waits. It becomes an ordinary task on activation.
type ChainLink struct {
	NextID    string `json:"next_id"`
	DelayDays int    `json:"delay_days"`
	Active    bool   `json:"active"`
	Repeating bool   `json:"repeating"`
}

// Check reports malformed markers. Older links without a mode repeat.
func (r Record) Chain() *ChainLink {
	raw, ok := r.Get("chain")
	if !ok {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["delay_days"] == nil || fields["active"] == nil {
		return nil
	}
	for key, value := range fields {
		switch key {
		case "next_id", "delay_days", "active", "repeating":
			if string(value) == "null" {
				return nil
			}
		default:
			return nil
		}
	}
	link := ChainLink{Repeating: true}
	if json.Unmarshal(raw, &link) != nil {
		return nil
	}
	return &link
}

func (c ChainLink) JSON() json.RawMessage {
	raw, _ := json.Marshal(c)
	return raw
}
