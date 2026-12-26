package memberships

import "time"

type Role string

const (
	RoleOwner  Role = "owner"
	RoleEditor Role = "editor"
	RoleMember Role = "member"
	RoleViewer Role = "viewer"
)

type Participant struct {
	UserID      int64   `json:"user_id"`
	Email       *string `json:"email"`
	DisplayName string  `json:"display_name"`
	Role        Role    `json:"role"`
}

// Companion is someone who shares, or shared, a trip with the caller.
type Companion struct {
	UserID      int64  `json:"user_id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
}

type Invitation struct {
	ID              int64      `json:"id"`
	TripID          int64      `json:"trip_id"`
	Email           string     `json:"email"`
	Role            Role       `json:"role"`
	InvitedByUserID int64      `json:"invited_by_user_id"`
	ExpiresAt       time.Time  `json:"expires_at"`
	AcceptedAt      *time.Time `json:"accepted_at"`
	RevokedAt       *time.Time `json:"revoked_at"`
	DeclinedAt      *time.Time `json:"declined_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	Token           string     `json:"token,omitempty"`
}

type ReceivedInvitation struct {
	ID          int64     `json:"id"`
	TripID      int64     `json:"trip_id"`
	TripName    string    `json:"trip_name"`
	Destination string    `json:"destination"`
	StartDate   string    `json:"start_date"`
	EndDate     string    `json:"end_date"`
	Role        Role      `json:"role"`
	InviterName string    `json:"inviter_name"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type InvitationInput struct {
	Email string `json:"email"`
	Role  Role   `json:"role"`
}

type AcceptInput struct {
	Token string `json:"token"`
}

type RoleInput struct {
	Role Role `json:"role"`
}

type TransferInput struct {
	UserID int64 `json:"user_id"`
}

type JoinLink struct {
	Role      Role      `json:"role"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	// Stored form: the store fills these, the service turns them into Token.
	nonce, hash []byte
}

type JoinLinkInput struct {
	Role Role `json:"role"`
}

// JoinPreview is the only trip data a code holder sees before signing in.
type JoinPreview struct {
	TripID        int64     `json:"trip_id"`
	TripName      string    `json:"trip_name"`
	Destination   string    `json:"destination"`
	StartDate     string    `json:"start_date"`
	EndDate       string    `json:"end_date"`
	TimeZone      string    `json:"time_zone"`
	InviterName   string    `json:"inviter_name"`
	TravelerCount int       `json:"traveler_count"`
	Role          Role      `json:"role"`
	ExpiresAt     time.Time `json:"expires_at"`
	nonce         []byte
}
