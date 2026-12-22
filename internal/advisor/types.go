// Package advisor asks Claude for trading suggestions a few times a day. It never trades.
package advisor

import "time"

type Item struct {
	Symbol string `json:"symbol"`
	Action string `json:"action"`
	Reason string `json:"reason"`
	Levels string `json:"levels"`
	Risk   string `json:"risk"`
}

type Advice struct {
	Summary string `json:"summary"`
	Items   []Item `json:"items"`
}

type Record struct {
	At     time.Time `json:"at"`
	Model  string    `json:"model"`
	Manual bool      `json:"manual,omitempty"` // asked for with the button
	Advice
	Tracks []Track `json:"tracks,omitempty"` // parallel to Items
}
