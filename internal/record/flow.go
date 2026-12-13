package record

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/marcus/tasks/internal/checklist"
	"io"
	"regexp"
	"strings"
)

// A task owns a snapshot of its possible follow-ups. Edges refer to template
// keys, never to mutable live tasks. Each child carries its own next cursor.
type Flow struct {
	CurrentID string     `json:"current_id"`
	Steps     []FlowStep `json:"steps"`
}

type FlowStep struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Next      []FlowEdge `json:"next"`
	MaxOpen   int        `json:"max_open"`
	Checklist []string   `json:"checklist"`
}

type FlowEdge struct {
	ID        string   `json:"id"`
	DelayDays int      `json:"delay_days"`
	Weather   *Weather `json:"weather,omitempty"`
}

type Weather struct {
	City      string `json:"city"`
	Condition string `json:"condition"`
}

type FlowOrigin struct {
	FlowID string `json:"flow_id"`
	StepID string `json:"step_id"`
}

var cityID = regexp.MustCompile(`^[0-9]+$`)

func (w Weather) Valid() bool {
	switch w.Condition {
	case "clear", "dry", "rain", "snow", "frost":
		return cityID.MatchString(w.City)
	}
	return false
}

func readObject(raw []byte, out any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(out) == nil && decoder.Decode(new(any)) == io.EOF
}

func (r Record) FlowOrigin() (FlowOrigin, bool) {
	raw, found := r.Get("flow_origin")
	var origin FlowOrigin
	if !found || !readObject(raw, &origin) || origin.StepID == "" || origin.FlowID == "" {
		return FlowOrigin{}, false
	}
	return origin, true
}

func (r Record) WeatherHold() (Weather, bool) {
	raw, found := r.Get("weather_hold")
	var weather Weather
	if !found || !readObject(raw, &weather) || !weather.Valid() {
		return Weather{}, false
	}
	return weather, true
}

// ParseFlow validates one finite graph, without following any edges. A
// cycle is valid. Each DONE executes just the current step's outgoing list.
func ParseFlow(raw []byte) (Flow, error) {
	var graph Flow
	if !readObject(raw, &graph) {
		return Flow{}, errors.New("expected a flow with current_id and steps")
	}
	index := make(map[string]bool)
	for i := range graph.Steps {
		step := &graph.Steps[i]
		if strings.TrimSpace(step.ID) == "" || strings.TrimSpace(step.ID) != step.ID || index[step.ID] {
			return Flow{}, errors.New("give each follow-up step a distinct nonblank id")
		}
		if strings.TrimSpace(step.Title) == "" || strings.ContainsAny(step.Title, "\r\n") {
			return Flow{}, errors.New("each follow-up needs a single-line title")
		}
		if step.MaxOpen < 0 {
			return Flow{}, errors.New("max_open must be a nonnegative integer")
		}
		if step.Next == nil {
			step.Next = []FlowEdge{}
		}
		if step.Checklist == nil {
			step.Checklist = []string{}
		}
		// The same limits a task's own checklist has (ADR 0018), since each
		// copy the step creates gets these entries.
		if len(step.Checklist) > checklist.MaxItems {
			return Flow{}, fmt.Errorf("a checklist holds at most %d items", checklist.MaxItems)
		}
		for _, line := range step.Checklist {
			if strings.TrimSpace(line) == "" || strings.ContainsAny(line, "\r\n") {
				return Flow{}, errors.New("checklist items must each contain one nonblank line")
			}
			if len(line) > checklist.MaxTitleBytes {
				return Flow{}, fmt.Errorf("a checklist item is at most %d bytes", checklist.MaxTitleBytes)
			}
		}
		index[step.ID] = true
	}
	current := false
	for _, step := range graph.Steps {
		if step.ID == graph.CurrentID {
			current = len(step.Next) > 0
		}
		for _, edge := range step.Next {
			if !index[edge.ID] {
				return Flow{}, errors.New("a follow-up points to a missing step")
			}
			if edge.DelayDays < 0 || edge.DelayDays > MaxChainDays {
				return Flow{}, errors.New("delay_days must be a nonnegative number of days in the calendar")
			}
			if edge.Weather != nil && !edge.Weather.Valid() {
				return Flow{}, errors.New("weather needs a numeric city id and clear, dry, rain, snow or frost")
			}
		}
	}
	if !current {
		return Flow{}, errors.New("the current step must have at least one follow-up")
	}
	return graph, nil
}
