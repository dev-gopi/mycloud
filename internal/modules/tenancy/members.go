package tenancy

import "time"

// OrganizationMember is a safe, tenant-scoped view of a membership. It never
// exposes identity-provider tokens or internal authorization records.
type OrganizationMember struct {
	UserID      string    `json:"user_id"`
	Email       string    `json:"email,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	Status      string    `json:"status"`
	IsRootUser  bool      `json:"is_root_user"`
	Roles       []string  `json:"roles"`
	JoinedAt    time.Time `json:"joined_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func (m OrganizationMember) GetID() string { return m.UserID }
