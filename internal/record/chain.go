package record

import "encoding/json"

// MaxChainDays spans the four-digit Gregorian calendar and bounds day math
// before a caller checks the actual completion date.
const MaxChainDays = 3652058

// ChainLink belongs to one task. DelayDays is the interval from this task's
// completion to the next task's start. A zero link means no membership.
type ChainLink struct {
	NextID    string `json:"next_id"`
	DelayDays int    `json:"delay_days"`
	Active    bool   `json:"active"`
}

// Chain returns a zero link for a malformed marker. Check reports it, while a
// tolerant reader must not mistake a missing active flag for an inactive step.
func (r Record) Chain() ChainLink {
	raw, ok := r.Get("chain")
	if !ok {
		return ChainLink{}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 3 {
		return ChainLink{}
	}
	var link ChainLink
	if json.Unmarshal(fields["next_id"], &link.NextID) != nil ||
		string(fields["delay_days"]) == "null" || json.Unmarshal(fields["delay_days"], &link.DelayDays) != nil ||
		string(fields["active"]) == "null" || json.Unmarshal(fields["active"], &link.Active) != nil {
		return ChainLink{}
	}
	return link
}

func (c ChainLink) JSON() json.RawMessage {
	raw, _ := json.Marshal(c) // A string, an integer and a boolean.
	return raw
}
