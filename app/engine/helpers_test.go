package engine

import (
	"encoding/json"
	"time"

	"github.com/Divyakumar3123/alert-engine/app/alert"
)

// savedAlert is an alert as a trader reads it.
type savedAlert struct {
	ID        string             `json:"alert_id"`
	RuleID    string             `json:"rule_id"`
	Symbol    string             `json:"symbol"`
	Triggered time.Time          `json:"triggered_at"`
	Detected  time.Time          `json:"detected_at"`
	Values    map[string]float64 `json:"values"`
	Headline  string             `json:"headline"`
}

func readAlerts(alerts *alert.Repository, user string) ([]savedAlert, error) {
	saved, err := alerts.Since(user, time.Time{})
	if err != nil {
		return nil, err
	}
	list := make([]savedAlert, len(saved))
	for i, raw := range saved {
		if err := json.Unmarshal(raw, &list[i]); err != nil {
			return nil, err
		}
	}
	return list, nil
}
