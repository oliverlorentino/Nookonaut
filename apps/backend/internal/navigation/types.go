package navigation

type Candidate struct {
	ID       string  `json:"target_id"`
	Bearing  float64 `json:"relative_deg"`
	Hint     string  `json:"hint"`
	Distance float64 `json:"path_m"`
}

type Result struct {
	Status  string  `json:"status"`
	Data    any     `json:"data,omitempty"`
	Actual  float64 `json:"actual_m"`
	Stopped bool    `json:"stop_confirmed"`
	Motion  bool    `json:"motion"`
	Reason  string  `json:"reason,omitempty"`
}
