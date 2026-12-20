package domain

type OnboardingStep struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Summary    string `json:"summary"`
	Detail     string `json:"detail,omitempty"`
	Hint       string `json:"hint,omitempty"`
	ActionKind string `json:"actionKind,omitempty"`
}

type OnboardingStatus struct {
	CompletedCount int              `json:"completedCount"`
	TotalCount     int              `json:"totalCount"`
	AllCompleted   bool             `json:"allCompleted"`
	Dismissed      bool             `json:"dismissed"`
	Steps          []OnboardingStep `json:"steps"`
	CheckedAt      int64            `json:"checkedAt"`
}
