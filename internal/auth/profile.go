package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"travel-planner/travel-planner-api/internal/apperror"
	"travel-planner/travel-planner-api/internal/httpx"
)

const maxPhotoBytes = 5 << 20

// Photo types we accept, by sniffed content type, with the extension ImageKit stores.
var photoTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}

type ProfileStore interface {
	UpdateDisplayName(ctx context.Context, userID int64, displayName string) (User, error)
	SetAvatar(ctx context.Context, userID int64, url, fileID *string) (User, *string, error)
}

type Profile struct {
	store      ProfileStore
	privateKey string
	uploadURL  string
	filesURL   string
	client     *http.Client
}

// NewProfile uploads photos to ImageKit with the account's private key; upload is disabled while it is blank.
func NewProfile(store ProfileStore, imageKitPrivateKey string) *Profile {
	return &Profile{
		store: store, privateKey: imageKitPrivateKey,
		uploadURL: "https://upload.imagekit.io/api/v1/files/upload",
		filesURL:  "https://api.imagekit.io/v1/files/",
		client:    &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func RegisterProfile(r chi.Router, p *Profile) {
	r.Patch("/me", p.update)
	r.Put("/me/avatar", p.uploadAvatar)
	r.Delete("/me/avatar", p.removeAvatar)
}

func (p *Profile) update(w http.ResponseWriter, r *http.Request) {
	user, ok := CurrentUser(r.Context())
	if !ok {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var in struct {
		DisplayName *string `json:"display_name"`
	}
	if err := httpx.Decode(w, r, &in); err != nil {
		httpx.Error(w, err)
		return
	}
	name := ""
	if in.DisplayName != nil {
		name = strings.TrimSpace(*in.DisplayName)
	}
	if name == "" || utf8.RuneCountInString(name) > 200 {
		httpx.Error(w, fmt.Errorf("%w: display name must be 1–200 characters", apperror.ErrInvalid))
		return
	}
	updated, err := p.store.UpdateDisplayName(r.Context(), user.ID, name)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, updated)
}

func (p *Profile) removeAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := CurrentUser(r.Context())
	if !ok {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	p.setAvatar(w, r, user.ID, nil, nil)
}

// uploadAvatar takes multipart field "photo", checks it really is a small image, and stores it in ImageKit.
func (p *Profile) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := CurrentUser(r.Context())
	if !ok {
		httpx.JSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if p.privateKey == "" {
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Profile photo upload is not configured."})
		return
	}
	invalid := fmt.Errorf("%w: photo must be a JPEG, PNG, GIF or WebP image under 5 MB", apperror.ErrInvalid)
	r.Body = http.MaxBytesReader(w, r.Body, maxPhotoBytes+64<<10)
	reader, err := r.MultipartReader()
	if err != nil {
		httpx.Error(w, invalid)
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "photo" {
		httpx.Error(w, invalid)
		return
	}
	photo, err := io.ReadAll(io.LimitReader(part, maxPhotoBytes+1))
	ext, allowed := photoTypes[http.DetectContentType(photo)]
	if err != nil || len(photo) == 0 || len(photo) > maxPhotoBytes || !allowed {
		httpx.Error(w, invalid)
		return
	}
	avatarURL, fileID, err := p.send(r.Context(), photo, "avatar"+ext)
	if err != nil {
		// Never return or log the provider's payload.
		httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Photo upload is temporarily unavailable. Please try again."})
		return
	}
	p.setAvatar(w, r, user.ID, &avatarURL, &fileID)
}

// setAvatar saves the new photo (nil removes it), then deletes whichever ImageKit file is no longer used.
func (p *Profile) setAvatar(w http.ResponseWriter, r *http.Request, userID int64, avatarURL, fileID *string) {
	updated, previous, err := p.store.SetAvatar(r.Context(), userID, avatarURL, fileID)
	if err != nil {
		if fileID != nil {
			p.deleteFile(r.Context(), *fileID)
		}
		httpx.Error(w, err)
		return
	}
	if previous != nil {
		p.deleteFile(r.Context(), *previous)
	}
	httpx.JSON(w, http.StatusOK, updated)
}

// deleteFile is best effort: a failure leaves an unused file in ImageKit, never a broken profile.
func (p *Profile) deleteFile(ctx context.Context, fileID string) {
	if p.privateKey == "" {
		return
	}
	// Survive disconnects, but leave time to return the saved profile.
	deadline := time.Now().Add(2 * time.Second)
	if requestDeadline, ok := ctx.Deadline(); ok && requestDeadline.Add(-250*time.Millisecond).Before(deadline) {
		deadline = requestDeadline.Add(-250 * time.Millisecond)
	}
	if !time.Now().Before(deadline) {
		return
	}
	cleanup, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(cleanup, http.MethodDelete, p.filesURL+url.PathEscape(fileID), nil)
	if err != nil {
		return
	}
	req.SetBasicAuth(p.privateKey, "")
	res, err := p.client.Do(req)
	if err != nil {
		slog.Warn("imagekit file delete failed", "error_type", fmt.Sprintf("%T", err))
		return
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotFound {
		slog.Warn("imagekit file delete failed", "status", res.StatusCode)
	}
}

func (p *Profile) send(ctx context.Context, photo []byte, fileName string) (string, string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", fileName)
	if err != nil {
		return "", "", err
	}
	_, _ = file.Write(photo)
	_ = form.WriteField("fileName", fileName)
	_ = form.WriteField("folder", "/avatars")
	if err := form.Close(); err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.uploadURL, &body)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.SetBasicAuth(p.privateKey, "")
	res, err := p.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var uploaded struct {
		URL    string `json:"url"`
		FileID string `json:"fileId"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&uploaded) != nil {
		return "", "", fmt.Errorf("imagekit upload failed with status %d", res.StatusCode)
	}
	parsed, err := url.Parse(uploaded.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || utf8.RuneCountInString(uploaded.URL) > 2048 ||
		uploaded.FileID == "" || utf8.RuneCountInString(uploaded.FileID) > 100 {
		if uploaded.FileID != "" && utf8.RuneCountInString(uploaded.FileID) <= 100 {
			p.deleteFile(ctx, uploaded.FileID)
		}
		return "", "", fmt.Errorf("imagekit returned an unusable file")
	}
	return uploaded.URL, uploaded.FileID, nil
}
