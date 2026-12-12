package memberships

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
)

type testStore struct {
	Store
	role       Role
	called     bool
	email      string
	tokenHash  []byte
	expiresAt  time.Time
	invitation Invitation
	link       JoinLink
}

func (s *testStore) Role(context.Context, int64, int64) (Role, error) {
	if s.role == "" {
		return "", apperror.ErrNotFound
	}
	return s.role, nil
}

func (s *testStore) CreateInvitation(_ context.Context, _, _ int64, email string, _ Role, tokenHash []byte, expiresAt time.Time) (Invitation, error) {
	s.called, s.email, s.tokenHash, s.expiresAt = true, email, append([]byte(nil), tokenHash...), expiresAt
	return s.invitation, nil
}

func (s *testStore) AcceptInvitation(context.Context, auth.User, []byte, time.Time) (Participant, error) {
	s.called = true
	return Participant{UserID: 2, Role: RoleEditor}, nil
}

func (s *testStore) ReceivedInvitations(context.Context, auth.User, time.Time) ([]ReceivedInvitation, error) {
	s.called = true
	return []ReceivedInvitation{{ID: 1}}, nil
}

func (s *testStore) AcceptInvitationByID(context.Context, auth.User, int64, time.Time) (Participant, error) {
	s.called = true
	return Participant{UserID: 2, Role: RoleEditor}, nil
}

func (s *testStore) DeclineInvitation(context.Context, auth.User, int64, time.Time) error {
	s.called = true
	return nil
}

func (s *testStore) CreateJoinLink(_ context.Context, _, _ int64, role Role, nonce, hash []byte, expiresAt time.Time) (JoinLink, error) {
	s.called = true
	s.link = JoinLink{Role: role, ExpiresAt: expiresAt, nonce: nonce, hash: hash}
	return s.link, nil
}

func (s *testStore) JoinLink(context.Context, int64, time.Time) (JoinLink, error) {
	return s.link, nil
}

func (s *testStore) JoinPreview(_ context.Context, hash []byte, _ time.Time) (JoinPreview, error) {
	if s.link.hash == nil {
		return JoinPreview{}, nil // tests that do not make a code
	}
	if !bytes.Equal(hash, s.link.hash) {
		return JoinPreview{}, apperror.ErrNotFound
	}
	return JoinPreview{nonce: s.link.nonce}, nil
}

func (s *testStore) JoinByLink(context.Context, auth.User, []byte, time.Time) (Participant, error) {
	s.called = true
	return Participant{UserID: 2, Role: RoleMember}, nil
}

var testSecret = []byte("0123456789abcdef0123456789abcdef")

func TestJoinLinkIsOwnerOnlyAndValidatesRole(t *testing.T) {
	for _, tc := range []struct {
		role  Role
		input Role
		want  error
	}{
		{RoleOwner, RoleMember, nil},
		{RoleEditor, RoleMember, apperror.ErrForbidden},
		{RoleMember, RoleMember, apperror.ErrForbidden},
		{RoleViewer, RoleViewer, apperror.ErrForbidden},
		{RoleOwner, RoleOwner, apperror.ErrInvalid},
		{RoleOwner, "admin", apperror.ErrInvalid},
	} {
		store := &testStore{role: tc.role}
		link, err := NewService(store).WithJoinLinkSecret(testSecret).CreateJoinLink(context.Background(), 1, 1, JoinLinkInput{Role: tc.input})
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s creating %s: got %v, want %v", tc.role, tc.input, err, tc.want)
		}
		if tc.want != nil && store.called {
			t.Fatalf("%s reached the store", tc.role)
		}
		if tc.want == nil {
			raw, decodeErr := base64.RawURLEncoding.DecodeString(link.Token)
			if decodeErr != nil || len(raw) != 32 || len(link.Token) != 43 {
				t.Fatalf("token must be 32 random bytes, got %q", link.Token)
			}
			if got := time.Until(link.ExpiresAt); got < 6*24*time.Hour || got > 7*24*time.Hour {
				t.Fatalf("expiry should be about 7 days, got %v", got)
			}
		}
	}
}

func TestJoinByLinkRequiresVerifiedEmailAndWellFormedToken(t *testing.T) {
	email := "a@example.com"
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, tc := range []struct {
		name  string
		user  auth.User
		token string
		want  error
	}{
		{"verified", auth.User{ID: 2, Email: &email, EmailVerified: true}, token, nil},
		{"unverified", auth.User{ID: 2, Email: &email}, token, apperror.ErrForbidden},
		{"no email", auth.User{ID: 2}, token, apperror.ErrForbidden},
		{"short token", auth.User{ID: 2, Email: &email, EmailVerified: true}, "abc", apperror.ErrNotFound},
		{"blank token", auth.User{ID: 2, Email: &email, EmailVerified: true}, "  ", apperror.ErrNotFound},
	} {
		store := &testStore{}
		_, err := NewService(store).JoinByLink(context.Background(), tc.user, tc.token)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
		}
		if tc.want != nil && store.called {
			t.Fatalf("%s reached the store", tc.name)
		}
	}
}

func TestRequireNonViewer(t *testing.T) {
	for _, tc := range []struct {
		role Role
		want error
	}{
		{RoleOwner, nil},
		{RoleEditor, nil},
		{RoleMember, nil},
		{RoleViewer, apperror.ErrForbidden},
		{"", apperror.ErrNotFound},
	} {
		if err := NewService(&testStore{role: tc.role}).RequireNonViewer(context.Background(), 1, 2); !errors.Is(err, tc.want) {
			t.Fatalf("role %q: got %v, want %v", tc.role, err, tc.want)
		}
	}
}

func TestInboxRequiresVerifiedEmail(t *testing.T) {
	email, blank := "traveler@example.com", "  "
	for _, user := range []auth.User{
		{ID: 1}, {ID: 1, Email: &email}, {ID: 1, Email: &blank, EmailVerified: true},
	} {
		store := &testStore{}
		service := NewService(store)
		if _, err := service.ReceivedInvitations(context.Background(), user); !errors.Is(err, apperror.ErrForbidden) {
			t.Fatalf("inbox verification: %v", err)
		}
		if _, err := service.AcceptInvitationByID(context.Background(), user, 1); !errors.Is(err, apperror.ErrNotFound) {
			t.Fatalf("accept verification: %v", err)
		}
		if err := service.DeclineInvitation(context.Background(), user, 1); !errors.Is(err, apperror.ErrNotFound) || store.called {
			t.Fatalf("unverified inbox action reached repository: %v", err)
		}
	}
	store := &testStore{}
	service := NewService(store)
	user := auth.User{ID: 2, Email: &email, EmailVerified: true}
	if _, err := service.ReceivedInvitations(context.Background(), user); err != nil || !store.called {
		t.Fatalf("verified inbox: %v", err)
	}
	store.called = false
	if _, err := service.AcceptInvitationByID(context.Background(), user, 1); err != nil || !store.called {
		t.Fatalf("verified accept: %v", err)
	}
	store.called = false
	if err := service.DeclineInvitation(context.Background(), user, 1); err != nil || !store.called {
		t.Fatalf("verified decline: %v", err)
	}
}

func TestAuthorizationMatrix(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		role                   Role
		participant, edit, own error
	}{
		{RoleOwner, nil, nil, nil},
		{RoleEditor, nil, nil, apperror.ErrForbidden},
		{RoleMember, nil, apperror.ErrForbidden, apperror.ErrForbidden},
		{RoleViewer, nil, apperror.ErrForbidden, apperror.ErrForbidden},
		{"", apperror.ErrNotFound, apperror.ErrNotFound, apperror.ErrNotFound},
	} {
		service := NewService(&testStore{role: tc.role})
		for name, check := range map[string]struct {
			got  error
			want error
		}{
			"participant": {service.RequireParticipant(ctx, 1, 1), tc.participant},
			"editor":      {service.RequireEditor(ctx, 1, 1), tc.edit},
			"owner":       {service.RequireOwner(ctx, 1, 1), tc.own},
		} {
			if !errors.Is(check.got, check.want) || (check.want == nil && check.got != nil) {
				t.Fatalf("%s as %q: got %v, want %v", name, tc.role, check.got, check.want)
			}
		}
	}
}

func TestInvitationValidationAndToken(t *testing.T) {
	store := &testStore{role: RoleOwner, invitation: Invitation{ID: 1}}
	service := NewService(store)
	before := time.Now().UTC()
	invitation, err := service.CreateInvitation(context.Background(), 1, 2, InvitationInput{Email: " Traveler@Example.COM ", Role: RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(invitation.Token)
	if err != nil || len(raw) != 32 || len(store.tokenHash) != 32 {
		t.Fatalf("invalid generated token: %v, %d raw bytes, %d hash bytes", err, len(raw), len(store.tokenHash))
	}
	if store.email != "traveler@example.com" || store.expiresAt.Before(before.Add(7*24*time.Hour-time.Second)) {
		t.Fatalf("invitation was not normalized: %q, %s", store.email, store.expiresAt)
	}
	for _, input := range []InvitationInput{{Email: "not an email", Role: RoleEditor}, {Email: "a@example.com", Role: RoleOwner}} {
		store.called = false
		if _, err := service.CreateInvitation(context.Background(), 1, 2, input); !errors.Is(err, apperror.ErrInvalid) || store.called {
			t.Fatalf("invalid invitation reached repository: %v", err)
		}
	}
}

func TestAcceptanceRequiresVerifiedEmail(t *testing.T) {
	email := "traveler@example.com"
	store := &testStore{}
	service := NewService(store)
	for _, user := range []auth.User{{ID: 1}, {ID: 1, Email: &email}} {
		if _, err := service.AcceptInvitation(context.Background(), user, "token"); !errors.Is(err, apperror.ErrInvalid) || store.called {
			t.Fatalf("unverified user reached repository: %v", err)
		}
	}
	user := auth.User{ID: 1, Email: &email, EmailVerified: true}
	if _, err := service.AcceptInvitation(context.Background(), user, "token"); err != nil || !store.called {
		t.Fatalf("verified user could not accept: %v", err)
	}
}

// The database keeps a hash and a nonce, never the code. The owner can still get the same code back,
// and it only works under the secret it was made with.
func TestJoinCodeIsDerivedNotStored(t *testing.T) {
	store := &testStore{role: RoleOwner}
	service := NewService(store).WithJoinLinkSecret(testSecret)
	made, err := service.CreateJoinLink(context.Background(), 1, 1, JoinLinkInput{Role: RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(store.link.hash, tokenHash(made.Token)) || len(store.link.hash) != 32 {
		t.Fatal("stored hash must be the SHA-256 of the code")
	}
	if bytes.Contains(store.link.nonce, []byte(made.Token)) || store.link.Token != "" {
		t.Fatal("the code itself must not reach the store")
	}
	again, err := service.JoinLink(context.Background(), 1, 1)
	if err != nil || again.Token != made.Token {
		t.Fatalf("owner must get the same code back: %v, %q vs %q", err, again.Token, made.Token)
	}
	if _, err := service.JoinPreview(context.Background(), made.Token); err != nil {
		t.Fatalf("the code must work under its own secret: %v", err)
	}
	other := NewService(store).WithJoinLinkSecret([]byte("a-different-secret-of-32-chars!!!"))
	if _, err := other.JoinLink(context.Background(), 1, 1); !errors.Is(err, apperror.ErrNotFound) {
		t.Fatalf("a code made under another secret must read as missing, got %v", err)
	}
	// Changing the secret is how a leak is stopped: old codes must not preview or join.
	if _, err := other.JoinPreview(context.Background(), made.Token); !errors.Is(err, apperror.ErrNotFound) {
		t.Fatalf("old code must not preview under a new secret, got %v", err)
	}
	email := "a@example.com"
	store.called = false
	if _, err := other.JoinByLink(context.Background(), auth.User{ID: 2, Email: &email, EmailVerified: true}, made.Token); !errors.Is(err, apperror.ErrNotFound) || store.called {
		t.Fatalf("old code must not join under a new secret, got %v (store reached: %v)", err, store.called)
	}
}

func TestJoinCodesNeedASecret(t *testing.T) {
	store := &testStore{role: RoleOwner}
	service := NewService(store)
	if _, err := service.CreateJoinLink(context.Background(), 1, 1, JoinLinkInput{Role: RoleMember}); !errors.Is(err, ErrJoinLinksDisabled) {
		t.Fatalf("got %v", err)
	}
	if _, err := service.JoinLink(context.Background(), 1, 1); !errors.Is(err, ErrJoinLinksDisabled) {
		t.Fatalf("got %v", err)
	}
	if store.called {
		t.Fatal("nothing may be stored without a secret")
	}
}
