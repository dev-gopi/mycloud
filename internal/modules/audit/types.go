package audit

import "time"

// Event is a normalized, read-only representation of an organization audit event.
// Events from IAM and inventory keep their original immutable source records.
type Event struct {
	ID             string         `json:"id"`
	Source         string         `json:"source"`
	OrganizationID string         `json:"organization_id"`
	ProjectID      string         `json:"project_id,omitempty"`
	ResourceID     string         `json:"resource_id,omitempty"`
	ActorUserID    string         `json:"actor_user_id"`
	TargetUserID   string         `json:"target_user_id,omitempty"`
	Action         string         `json:"action"`
	Metadata       map[string]any `json:"metadata"`
	OccurredAt     time.Time      `json:"occurred_at"`
}

type Filters struct {
	ActorUserID  string
	TargetUserID string
	Action       string
	From         *time.Time
	To           *time.Time
	PageSize     int
	PageToken    string
}

type Page struct {
	Items         []Event `json:"items"`
	NextPageToken string  `json:"next_page_token,omitempty"`
}
