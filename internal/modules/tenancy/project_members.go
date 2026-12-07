package tenancy

import "time"

// ProjectMember is a safe project-scoped membership view. It exposes neither
// identity-provider credentials nor internal IAM binding identifiers.
type ProjectMember struct {
	UserID           string    `json:"user_id"`
	Email            string    `json:"email,omitempty"`
	DisplayName      string    `json:"display_name,omitempty"`
	Status           string    `json:"status"`
	IsProjectCreator bool      `json:"is_project_creator"`
	Roles            []string  `json:"roles"`
	JoinedAt         time.Time `json:"joined_at"`
	CreatedAt        time.Time `json:"created_at"`
}

func (m ProjectMember) GetID() string { return m.UserID }
