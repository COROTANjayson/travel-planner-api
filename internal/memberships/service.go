package memberships

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"time"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
)

type Store interface {
	Role(context.Context, int64, int64) (Role, error)
	ListMembers(context.Context, int64) ([]Participant, error)
	TravelCompanions(context.Context, int64) ([]Companion, error)
	CreateInvitation(context.Context, int64, int64, string, Role, []byte, time.Time) (Invitation, error)
	ListInvitations(context.Context, int64, int, int, bool) ([]Invitation, error)
	RevokeInvitation(context.Context, int64, int64, int64) error
	AcceptInvitation(context.Context, auth.User, []byte, time.Time) (Participant, error)
	ReceivedInvitations(context.Context, auth.User, time.Time) ([]ReceivedInvitation, error)
	AcceptInvitationByID(context.Context, auth.User, int64, time.Time) (Participant, error)
	DeclineInvitation(context.Context, auth.User, int64, time.Time) error
	UpdateRole(context.Context, int64, int64, int64, Role) (Participant, error)
	RemoveMember(context.Context, int64, int64, int64) error
	TransferOwnership(context.Context, int64, int64, int64) error
	JoinLink(context.Context, int64, time.Time) (JoinLink, error)
	CreateJoinLink(ctx context.Context, ownerUserID, tripID int64, role Role, nonce, hash []byte, expiresAt time.Time) (JoinLink, error)
	UpdateJoinLinkRole(context.Context, int64, int64, Role, time.Time) (JoinLink, error)
	JoinPreview(ctx context.Context, tokenHash []byte, now time.Time) (JoinPreview, error)
	JoinByLink(ctx context.Context, user auth.User, tokenHash []byte, now time.Time) (Participant, error)
}

type Service struct {
	store      Store
	joinSecret []byte
}

func NewService(store Store) *Service { return &Service{store: store} }

func validRole(role Role) bool {
	return role == RoleEditor || role == RoleMember || role == RoleViewer
}

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value || len(value) > 320 {
		return "", fmt.Errorf("%w: email must be a valid address", apperror.ErrInvalid)
	}
	return value, nil
}

// require passes when the caller has one of the allowed roles; no roles means any participant.
func (s *Service) require(ctx context.Context, userID, tripID int64, allowed ...Role) error {
	role, err := s.store.Role(ctx, userID, tripID)
	if err != nil || len(allowed) == 0 || slices.Contains(allowed, role) {
		return err
	}
	return apperror.ErrForbidden
}

func (s *Service) RequireParticipant(ctx context.Context, userID, tripID int64) error {
	return s.require(ctx, userID, tripID)
}

func (s *Service) RequireEditor(ctx context.Context, userID, tripID int64) error {
	return s.require(ctx, userID, tripID, RoleOwner, RoleEditor)
}

func (s *Service) RequireNonViewer(ctx context.Context, userID, tripID int64) error {
	return s.require(ctx, userID, tripID, RoleOwner, RoleEditor, RoleMember)
}

func (s *Service) RequireOwner(ctx context.Context, userID, tripID int64) error {
	return s.require(ctx, userID, tripID, RoleOwner)
}

func (s *Service) ListMembers(ctx context.Context, userID, tripID int64) ([]Participant, error) {
	if err := s.RequireParticipant(ctx, userID, tripID); err != nil {
		return nil, err
	}
	return s.store.ListMembers(ctx, tripID)
}

func (s *Service) CreateInvitation(ctx context.Context, userID, tripID int64, in InvitationInput) (Invitation, error) {
	if err := s.RequireOwner(ctx, userID, tripID); err != nil {
		return Invitation{}, err
	}
	email, err := normalizeEmail(in.Email)
	if err != nil {
		return Invitation{}, err
	}
	if !validRole(in.Role) {
		return Invitation{}, fmt.Errorf("%w: role must be editor, member, or viewer", apperror.ErrInvalid)
	}
	token, err := newToken()
	if err != nil {
		return Invitation{}, err
	}
	hash := sha256.Sum256([]byte(token))
	invitation, err := s.store.CreateInvitation(ctx, userID, tripID, email, in.Role, hash[:], time.Now().UTC().Add(7*24*time.Hour))
	if err == nil {
		invitation.Token = token
	}
	return invitation, err
}

func newToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

const joinLinkLifetime = 7 * 24 * time.Hour

// ErrJoinLinksDisabled means no JOIN_LINK_SECRET is configured, so codes cannot be made or shown.
var ErrJoinLinksDisabled = errors.New("join codes are not configured")

// WithJoinLinkSecret sets the key join codes are derived from. Without it, owners cannot
// create or read codes; people holding an existing code can still preview and join.
func (s *Service) WithJoinLinkSecret(secret []byte) *Service {
	s.joinSecret = secret
	return s
}

func tokenHash(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

// joinToken derives the 43-character code from a stored nonce.
func (s *Service) joinToken(nonce []byte) string {
	mac := hmac.New(sha256.New, s.joinSecret)
	mac.Write(nonce)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// reveal turns a stored link into the owner's view. A code made under a different secret
// no longer matches its hash, so it reads as missing and the owner resets it.
func (s *Service) reveal(link JoinLink) (JoinLink, error) {
	link.Token = s.joinToken(link.nonce)
	if !hmac.Equal(tokenHash(link.Token), link.hash) {
		return JoinLink{}, apperror.ErrNotFound
	}
	link.nonce, link.hash = nil, nil
	return link, nil
}

func (s *Service) requireJoinOwner(ctx context.Context, userID, tripID int64) error {
	if err := s.RequireOwner(ctx, userID, tripID); err != nil {
		return err
	}
	if len(s.joinSecret) == 0 {
		return ErrJoinLinksDisabled
	}
	return nil
}

func (s *Service) JoinLink(ctx context.Context, userID, tripID int64) (JoinLink, error) {
	if err := s.requireJoinOwner(ctx, userID, tripID); err != nil {
		return JoinLink{}, err
	}
	link, err := s.store.JoinLink(ctx, tripID, time.Now().UTC())
	if err != nil {
		return JoinLink{}, err
	}
	return s.reveal(link)
}

// CreateJoinLink also serves as reset: it revokes the active code first.
func (s *Service) CreateJoinLink(ctx context.Context, userID, tripID int64, in JoinLinkInput) (JoinLink, error) {
	if err := s.requireJoinOwner(ctx, userID, tripID); err != nil {
		return JoinLink{}, err
	}
	if !validRole(in.Role) {
		return JoinLink{}, fmt.Errorf("%w: role must be editor, member, or viewer", apperror.ErrInvalid)
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return JoinLink{}, err
	}
	hash := tokenHash(s.joinToken(nonce))
	link, err := s.store.CreateJoinLink(ctx, userID, tripID, in.Role, nonce, hash, time.Now().UTC().Add(joinLinkLifetime))
	if err != nil {
		return JoinLink{}, err
	}
	return s.reveal(link)
}

func (s *Service) UpdateJoinLinkRole(ctx context.Context, userID, tripID int64, in JoinLinkInput) (JoinLink, error) {
	if err := s.requireJoinOwner(ctx, userID, tripID); err != nil {
		return JoinLink{}, err
	}
	if !validRole(in.Role) {
		return JoinLink{}, fmt.Errorf("%w: role must be editor, member, or viewer", apperror.ErrInvalid)
	}
	link, err := s.store.UpdateJoinLinkRole(ctx, userID, tripID, in.Role, time.Now().UTC())
	if err != nil {
		return JoinLink{}, err
	}
	return s.reveal(link)
}

// JoinPreview is public; every failure is the same not-found.
func (s *Service) JoinPreview(ctx context.Context, token string) (JoinPreview, error) {
	token = strings.TrimSpace(token)
	if len(token) != 43 {
		return JoinPreview{}, apperror.ErrNotFound
	}
	preview, err := s.store.JoinPreview(ctx, tokenHash(token), time.Now().UTC())
	if err != nil {
		return JoinPreview{}, err
	}
	// With a secret set, the code must be the one it derives: after the secret changes,
	// codes made under the old one stop working even though their hashes still match.
	if len(s.joinSecret) > 0 && !hmac.Equal([]byte(s.joinToken(preview.nonce)), []byte(token)) {
		return JoinPreview{}, apperror.ErrNotFound
	}
	preview.nonce = nil
	return preview, nil
}

func (s *Service) JoinByLink(ctx context.Context, user auth.User, token string) (Participant, error) {
	token = strings.TrimSpace(token)
	if len(token) != 43 {
		return Participant{}, apperror.ErrNotFound
	}
	if !verifiedEmail(user) {
		return Participant{}, apperror.ErrForbidden
	}
	if _, err := s.JoinPreview(ctx, token); err != nil {
		return Participant{}, err
	}
	return s.store.JoinByLink(ctx, user, tokenHash(token), time.Now().UTC())
}

func (s *Service) ListInvitations(ctx context.Context, userID, tripID int64, limit, offset int, pending bool) ([]Invitation, error) {
	if err := s.RequireOwner(ctx, userID, tripID); err != nil {
		return nil, err
	}
	return s.store.ListInvitations(ctx, tripID, limit, offset, pending)
}

func (s *Service) RevokeInvitation(ctx context.Context, userID, tripID, invitationID int64) error {
	if err := s.RequireOwner(ctx, userID, tripID); err != nil {
		return err
	}
	return s.store.RevokeInvitation(ctx, userID, tripID, invitationID)
}

func (s *Service) AcceptInvitation(ctx context.Context, user auth.User, token string) (Participant, error) {
	token = strings.TrimSpace(token)
	if token == "" || !verifiedEmail(user) {
		return Participant{}, fmt.Errorf("%w: invalid invitation", apperror.ErrInvalid)
	}
	hash := sha256.Sum256([]byte(token))
	return s.store.AcceptInvitation(ctx, user, hash[:], time.Now().UTC())
}

func verifiedEmail(user auth.User) bool {
	return user.Email != nil && user.EmailVerified && strings.TrimSpace(*user.Email) != ""
}

func (s *Service) TravelCompanions(ctx context.Context, user auth.User) ([]Companion, error) {
	return s.store.TravelCompanions(ctx, user.ID)
}

func (s *Service) ReceivedInvitations(ctx context.Context, user auth.User) ([]ReceivedInvitation, error) {
	if !verifiedEmail(user) {
		return nil, apperror.ErrForbidden
	}
	return s.store.ReceivedInvitations(ctx, user, time.Now().UTC())
}

func (s *Service) AcceptInvitationByID(ctx context.Context, user auth.User, id int64) (Participant, error) {
	if !verifiedEmail(user) || id <= 0 {
		return Participant{}, apperror.ErrNotFound
	}
	member, err := s.store.AcceptInvitationByID(ctx, user, id, time.Now().UTC())
	if errors.Is(err, apperror.ErrInvalid) {
		return Participant{}, apperror.ErrNotFound
	}
	return member, err
}

func (s *Service) DeclineInvitation(ctx context.Context, user auth.User, id int64) error {
	if !verifiedEmail(user) || id <= 0 {
		return apperror.ErrNotFound
	}
	return s.store.DeclineInvitation(ctx, user, id, time.Now().UTC())
}

func (s *Service) UpdateRole(ctx context.Context, ownerUserID, tripID, userID int64, role Role) (Participant, error) {
	if err := s.RequireOwner(ctx, ownerUserID, tripID); err != nil {
		return Participant{}, err
	}
	if ownerUserID == userID {
		return Participant{}, fmt.Errorf("%w: owner role cannot be changed", apperror.ErrConflict)
	}
	if !validRole(role) {
		return Participant{}, fmt.Errorf("%w: role must be editor, member, or viewer", apperror.ErrInvalid)
	}
	return s.store.UpdateRole(ctx, ownerUserID, tripID, userID, role)
}

func (s *Service) RemoveMember(ctx context.Context, callerUserID, tripID, userID int64) error {
	role, err := s.store.Role(ctx, callerUserID, tripID)
	if err != nil {
		return err
	}
	if role == RoleOwner && callerUserID == userID {
		return fmt.Errorf("%w: transfer ownership before leaving", apperror.ErrConflict)
	}
	if role != RoleOwner && callerUserID != userID {
		return apperror.ErrForbidden
	}
	return s.store.RemoveMember(ctx, callerUserID, tripID, userID)
}

func (s *Service) TransferOwnership(ctx context.Context, ownerUserID, tripID, newOwnerUserID int64) error {
	if err := s.RequireOwner(ctx, ownerUserID, tripID); err != nil {
		return err
	}
	if newOwnerUserID <= 0 || newOwnerUserID == ownerUserID {
		return fmt.Errorf("%w: new owner must be an existing member", apperror.ErrConflict)
	}
	return s.store.TransferOwnership(ctx, ownerUserID, tripID, newOwnerUserID)
}
