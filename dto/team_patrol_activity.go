package dto

// Policy qualification is not model authorization or a completed inspection.
type TeamPatrolActivityStatus struct {
	Policy           string `json:"policy"`
	WindowStart      int64  `json:"window_start"`
	WindowEnd        int64  `json:"window_end"`
	Minimum          int    `json:"minimum"`
	ObservedRequests *int   `json:"observed_requests"`
	CountCapped      bool   `json:"count_capped"`
	WindowComplete   bool   `json:"window_complete"`
	AllowModelReview bool   `json:"allow_model_review"`
	State            string `json:"state"`
}
