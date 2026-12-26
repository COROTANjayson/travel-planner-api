package memberships

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/auth"
	"travel-planner/travel-planner-api/internal/httpx"
)

func currentUser(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	user, ok := auth.CurrentUser(r.Context())
	if !ok {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	}
	return user, ok
}

func Register(r chi.Router, service *Service) {
	r.Get("/invitations", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		invitations, err := service.ReceivedInvitations(r.Context(), user)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, invitations)
	})
	r.Get("/me/travel-companions", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		companions, err := service.TravelCompanions(r.Context(), user)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, companions)
	})
	r.Post("/invitations/{invitationID}/accept", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		id, err := httpx.ID(r, "invitationID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		member, err := service.AcceptInvitationByID(r.Context(), user, id)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, member)
	})
	r.Post("/invitations/{invitationID}/decline", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		id, err := httpx.ID(r, "invitationID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		if err := service.DeclineInvitation(r.Context(), user, id); err != nil {
			httpx.Error(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Get("/trips/{tripID}/members", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		members, err := service.ListMembers(r.Context(), user.ID, tripID)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, members)
	})
	r.Post("/trips/{tripID}/invitations", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		var input InvitationInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		invitation, err := service.CreateInvitation(r.Context(), user.ID, tripID, input)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		w.Header().Set("Location", fmt.Sprintf("/api/v1/trips/%d/invitations/%d", tripID, invitation.ID))
		httpx.JSON(w, http.StatusCreated, invitation)
	})
	r.Get("/trips/{tripID}/invitations", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		limit, offset, err := httpx.Pagination(r)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		status := r.URL.Query().Get("status")
		if status != "" && status != "pending" {
			httpx.Error(w, fmt.Errorf("%w: status must be pending or omitted", apperror.ErrInvalid))
			return
		}
		invitations, err := service.ListInvitations(r.Context(), user.ID, tripID, limit, offset, status == "pending")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, invitations)
	})
	r.Delete("/trips/{tripID}/invitations/{invitationID}", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		invitationID, err := httpx.ID(r, "invitationID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		if err := service.RevokeInvitation(r.Context(), user.ID, tripID, invitationID); err != nil {
			httpx.Error(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Post("/invitations/accept", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		var input AcceptInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		member, err := service.AcceptInvitation(r.Context(), user, input.Token)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, member)
	})
	r.Put("/trips/{tripID}/members/{userID}", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		userID, err := httpx.ID(r, "userID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		var input RoleInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		member, err := service.UpdateRole(r.Context(), user.ID, tripID, userID, input.Role)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, member)
	})
	r.Delete("/trips/{tripID}/members/{userID}", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		userID, err := httpx.ID(r, "userID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		if err := service.RemoveMember(r.Context(), user.ID, tripID, userID); err != nil {
			httpx.Error(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Post("/trips/{tripID}/transfer-ownership", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		tripID, err := httpx.ID(r, "tripID")
		if err != nil {
			httpx.Error(w, err)
			return
		}
		var input TransferInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		if err := service.TransferOwnership(r.Context(), user.ID, tripID, input.UserID); err != nil {
			httpx.Error(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	r.Get("/trips/{tripID}/join-link", func(w http.ResponseWriter, r *http.Request) {
		user, tripID, ok := ownerRequest(w, r)
		if !ok {
			return
		}
		link, err := service.JoinLink(r.Context(), user.ID, tripID)
		if err != nil {
			joinLinkError(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, link)
	})
	r.Post("/trips/{tripID}/join-link", func(w http.ResponseWriter, r *http.Request) {
		user, tripID, ok := ownerRequest(w, r)
		if !ok {
			return
		}
		var input JoinLinkInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		link, err := service.CreateJoinLink(r.Context(), user.ID, tripID, input)
		if err != nil {
			joinLinkError(w, err)
			return
		}
		w.Header().Set("Location", fmt.Sprintf("/api/v1/trips/%d/join-link", tripID))
		httpx.JSON(w, http.StatusCreated, link)
	})
	r.Patch("/trips/{tripID}/join-link", func(w http.ResponseWriter, r *http.Request) {
		user, tripID, ok := ownerRequest(w, r)
		if !ok {
			return
		}
		var input JoinLinkInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		link, err := service.UpdateJoinLinkRole(r.Context(), user.ID, tripID, input)
		if err != nil {
			joinLinkError(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, link)
	})
	// The code travels in the body, never the path: the request log records paths.
	r.Post("/join", func(w http.ResponseWriter, r *http.Request) {
		user, ok := currentUser(w, r)
		if !ok {
			return
		}
		var input AcceptInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		member, err := service.JoinByLink(r.Context(), user, input.Token)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, member)
	})
}

func ownerRequest(w http.ResponseWriter, r *http.Request) (auth.User, int64, bool) {
	user, ok := currentUser(w, r)
	if !ok {
		return user, 0, false
	}
	tripID, err := httpx.ID(r, "tripID")
	if err != nil {
		httpx.Error(w, err)
		return user, 0, false
	}
	return user, tripID, true
}

// RegisterPublic mounts the one route that needs no sign-in: the trip preview a
// scanned code shows. It answers only for a valid code and returns no member data
// beyond the inviter's display name.
func RegisterPublic(r chi.Router, service *Service) {
	r.Post("/join/preview", func(w http.ResponseWriter, r *http.Request) {
		var input AcceptInput
		if err := httpx.Decode(w, r, &input); err != nil {
			httpx.Error(w, err)
			return
		}
		preview, err := service.JoinPreview(r.Context(), input.Token)
		if err != nil {
			httpx.Error(w, err)
			return
		}
		httpx.JSON(w, http.StatusOK, preview)
	})
}

// joinLinkError adds the one status specific to join codes; everything else is the shared mapping.
func joinLinkError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrJoinLinksDisabled) {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Join codes are not set up on this server."})
		return
	}
	httpx.Error(w, err)
}
