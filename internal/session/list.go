package session

import "time"

// Info describes a session using its directory and log.
type Info struct {
	StartedAt     time.Time
	Dir           string
	Model         string
	FirstUserLine string
	PeakTokens    int
}

// List returns workspace sessions in descending start time order.
func List(string) ([]Info, error) {
	return nil, nil
}
